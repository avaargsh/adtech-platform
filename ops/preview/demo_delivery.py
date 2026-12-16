"""Trusted local operator entry point; never a second trading or billing path."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from uuid import uuid4

ROOT = Path(__file__).resolve().parents[2]
ENV = ROOT / '.env'
OWNER = ROOT / '.adtech-demo-project'


def project_name(action, value):
    prefix = 'adtech-preview-test-evidence-' if action == 'test' else 'adtech-demo-'
    if not re.fullmatch(re.escape(prefix) + r'[a-z0-9][a-z0-9_-]{0,31}', value):
        raise ValueError('explicit disposable project name required: ' + prefix + '<lowercase-id>')
    return value


def invoke(args, *, capture=False, env=None):
    result = subprocess.run(args, cwd=ROOT, check=True, text=True, env=env,
                            stdout=subprocess.PIPE if capture else None,
                            stderr=subprocess.PIPE if capture else None)
    return result.stdout.strip() if capture else None


def compose(project, *args, capture=False):
    return invoke(['docker', 'compose', '--project-name', project, '--env-file', str(ENV),
                   '-f', 'compose.yaml', '-f', 'compose.console.yaml', '-f', 'compose.campaign.yaml',
                   *args], capture=capture)


def fresh(project):
    label = 'label=com.docker.compose.project=' + project
    for args in (['ps', '-aq'], ['volume', 'ls', '-q'], ['network', 'ls', '-q']):
        if invoke(['docker', *args, '--filter', label], capture=True):
            raise ValueError('project already has resources; refusing fresh initialization')


def require_env(project):
    if ENV.is_symlink() or not ENV.is_file() or ENV.stat().st_mode & 0o077:
        raise ValueError('private regular .env required')
    if OWNER.is_symlink() or not OWNER.is_file() or OWNER.stat().st_mode & 0o077 or OWNER.read_text().strip() != project:
        raise ValueError('project is not owned by this checkout')


def initialize(project):
    fresh(project)
    if ENV.exists() or ENV.is_symlink() or OWNER.exists() or OWNER.is_symlink():
        raise ValueError('fresh checkout without .env required; never rotate credentials')
    invoke(['sh', 'ops/preview/init-env.sh'])
    fd = os.open(OWNER, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, 'w') as f:
        f.write(project + '\n')
    require_env(project)


def canonical_timestamp(value):
    if not isinstance(value, str) or not re.fullmatch(r'\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,6})?(?:Z|[+-]\d{2}:\d{2})', value):
        raise ValueError('invalid authorization timestamp')
    stamp = datetime.fromisoformat(value.replace('Z', '+00:00')).astimezone(timezone.utc)
    base = stamp.isoformat(timespec='microseconds').removesuffix('+00:00').rstrip('0').rstrip('.')
    return base + 'Z'


def new_auction():
    return 'demo-' + uuid4().hex


def read_trade(project, auction):
    # Use the existing restricted reader inside the selected Compose project.
    return json.loads(compose(project, 'run', '--rm', '-T', '--no-deps', 'evidence', 'trade', auction, 'i', capture=True))


def execute(action, project):
    if action in ('up', 'test'):
        initialize(project)
    else:
        require_env(project)
    if action == 'up':
        compose(project, 'build', 'dsp')
        compose(project, 'up', '-d', '--wait', '--wait-timeout', '120', '--no-build', 'db', 'config', 'dsp', 'policy', 'reclaimer', 'console')
        print('Console: http://127.0.0.1:8787/ — run demo-seed before trading')
    elif action == 'seed':
        compose(project, 'run', '--rm', '-T', '--no-deps', 'configure')
        compose(project, 'run', '--rm', '-T', '--no-deps', 'client', 'ready')
    elif action == 'run':
        auction = new_auction()
        # Emit the lookup key before any uncertain transaction side effect.
        print('Query Auction ID: ' + auction + ' / Impression ID: i', flush=True)
        grant = compose(project, 'run', '--rm', '-T', '--no-deps', 'client', 'authorize-race', auction, capture=True)
        if not re.fullmatch(r'[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}', grant):
            raise ValueError('invalid grant; billing not attempted')
        p = read_trade(project, auction)
        if (p.get('scope'), p.get('tenant_id'), p.get('auction_id'), p.get('impression_id'), p.get('found')) != ('synthetic-preview', 'preview', auction, 'i', True) or (p.get('reservation') or {}).get('state') != 'reserved':
            raise ValueError('exact reserved trade required; billing not attempted')
        occurred = canonical_timestamp((p.get('authorization') or {}).get('issued_at'))
        compose(project, 'run', '--rm', '-T', '--no-deps', 'client', 'bill', grant, occurred, auction)
    elif action == 'test':
        env = dict(os.environ, COMPOSE_PROJECT_NAME=project, ADTECH_BROWSER_TEST='1')
        invoke(['bash', 'tests/smoke/compose_evidence.sh'], env=env)
    elif action == 'down':
        # Never delete containers, networks, credentials, or volumes here.
        # Explicitly target the profiled console as well as the default services.
        compose(project, 'stop', 'console', 'policy', 'reclaimer', 'config', 'dsp', 'db')
    else:
        raise ValueError('unsupported action')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['up', 'seed', 'run', 'test', 'down'])
    args = parser.parse_args()
    try:
        execute(args.action, project_name(args.action, os.environ.get('COMPOSE_PROJECT_NAME', '')))
    except (ValueError, OSError, subprocess.SubprocessError, TypeError, AttributeError):
        # Subprocess arguments/errors may contain authorization material. Never print them.
        print('Demo operation failed. Check project name, private environment and service readiness; no automatic retry/reset.', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
