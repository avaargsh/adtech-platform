#!/bin/bash
# Real signed HTTP trade and read-only evidence in a fresh disposable project.
set -euo pipefail
: "${COMPOSE_PROJECT_NAME:?fresh disposable project required}"
[[ "$COMPOSE_PROJECT_NAME" == adtech-ci-evidence-* || "$COMPOSE_PROJECT_NAME" == adtech-preview-test-evidence-* ]]
require_empty(){
  local found
  found=$(docker "$@" --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME")
  [[ -z "$found" ]] || { echo 'refusing existing Compose resources' >&2; exit 1; }
}
require_empty ps -aq
require_empty volume ls -q
require_empty network ls -q
# Browser mode uses the same disposable trading lifecycle and overlay.
compose(){
  if [[ "${ADTECH_BROWSER_TEST:-0}" == 1 ]]; then
    docker compose -f compose.yaml -f compose.console.yaml -f compose.campaign.yaml "$@"
  else
    docker compose "$@"
  fi
}
browser_check(){
  if [[ "${ADTECH_BROWSER_TEST:-0}" == 1 ]]; then
    python3 tests/smoke/console_browser.py "$@"
  fi
}
# Direct restricted-role SQL is the independent expected-value source, not
# the same Go projection or a privileged query. Secrets stay inside config.
config_read(){
  local capability=$1
  shift
  compose exec -T config sh -c '
    case "$1" in
      config) user=preview_reader; PGPASSWORD=$ADTECH_READER_PASSWORD ;;
      runtime) user=preview_runtime_reader; PGPASSWORD=$ADTECH_RUNTIME_READER_PASSWORD ;;
      publisher) user=preview_publisher; PGPASSWORD=$ADTECH_PUBLISHER_PASSWORD ;;
      *) exit 2 ;;
    esac
    shift
    export PGPASSWORD
    exec psql -X -h 127.0.0.1 -U "$user" -d adtech_config -qAt -v ON_ERROR_STOP=1 "$@"
  ' sh "$capability" "$@"
}
campaign_observe(){
  local phase=$1 desired effective historical version
  desired=$(config_read config <<'SQL'
SELECT json_build_object('tenant_id','preview','view','desired','found',true,'serving_verified',false,'generation',generation,'snapshot_version',version)
FROM adtech_config.read_desired_publication('preview');
SQL
)
  effective=$(config_read runtime <<'SQL'
SELECT json_build_object('tenant_id','preview','view','effective','found',true,'serving_verified',false,'generation',generation,'snapshot_version',snapshot_version,'runtime_version',runtime_version,'worker_ids',worker_ids)
FROM adtech_config.read_effective_runtime('preview');
SQL
)
  version=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["runtime_version"])' "$effective")
  historical=$(config_read runtime -v version="$version" <<'SQL'
SELECT json_build_object('tenant_id','preview','view','historical','found',true,'serving_verified',false,'requested_runtime_version',:'version','runtime_version',:'version','snapshot_version',snapshot_version,'routes',convert_from(snapshot_bytes,'UTF8')::json->'routes')
FROM adtech_config.read_runtime_manifest('preview',:'version');
SQL
)
  python3 tests/smoke/campaign_browser.py "$phase" --desired "$desired" --effective "$effective" --historical "$historical"
}
campaign_check(){
  [[ "$(config_read config -c 'SELECT current_user')" == preview_reader ]]
  [[ "$(config_read runtime -c 'SELECT current_user')" == preview_runtime_reader ]]
  if config_read runtime -c "SELECT * FROM adtech_config.read_desired_publication('preview')" >/dev/null 2>&1; then
    echo 'runtime reader unexpectedly read desired' >&2; return 1
  fi
  if config_read config -c "SELECT * FROM adtech_config.read_effective_runtime('preview')" >/dev/null 2>&1; then
    echo 'config reader unexpectedly read effective' >&2; return 1
  fi
  campaign_observe active
  # Advance the disposable fixture's desired pointer only, after trading and
  # financial checks have completed. No activation/worker/financial mutation.
  local snapshot advanced before after
  snapshot=$(config_read config -c "SELECT version FROM adtech_config.read_desired_publication('preview')")
  before=$(config_read runtime -c "SELECT row_to_json(r) FROM adtech_config.read_effective_runtime('preview') r")
  advanced=$(config_read publisher -v version="$snapshot" <<'SQL'
SELECT adtech_config.request_publication('preview','campaign-console-observation-two',1,:'version');
SQL
)
  [[ "$advanced" == 2 ]]
  after=$(config_read runtime -c "SELECT row_to_json(r) FROM adtech_config.read_effective_runtime('preview') r")
  [[ "$before" == "$after" ]]
  campaign_observe diverged
  compose stop config
  python3 tests/smoke/campaign_browser.py unavailable
  browser_check config-unavailable
  compose up -d --wait --wait-timeout 120 --no-build config
  campaign_observe recovered
  browser_check config-recovered
  [[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations WHERE tenant_id='preview'")" == 0 ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 1 ]]
  echo 'PASS: Campaign exact restricted readback, desired/effective divergence, historical absence, unavailable and recovery, unchanged financial evidence'
}
cleanup(){
  local status=$? cleanup_status=0
  trap - EXIT
  compose down -v --remove-orphans || cleanup_status=$?
  if (( status != 0 )); then exit "$status"; fi
  exit "$cleanup_status"
}
trap cleanup EXIT
client(){ compose run --rm -T --no-deps client "$@"; }
evidence(){ compose run --rm -T --no-deps evidence "$@"; }
sql(){ compose exec -T db psql -X -U postgres -d adtech -v ON_ERROR_STOP=1 -qAt -c "$1"; }

budget(){
  evidence budget | python3 -c '
import json,sys
p=json.load(sys.stdin)
assert p["scope"]=="synthetic-preview" and p["tenant_id"]=="preview"
assert p["observed_at"] and not p["truncated"] and not p["has_reconciliation_violations"]
assert len(p["accounts"])==1
a=p["accounts"][0]
assert a["campaign_id"]=="c" and a["currency"]=="USD" and a["limit_nano"]=="100000"
assert (a["reserved_nano"],a["consumed_nano"],a["available_nano"])==tuple(sys.argv[1:])
' "$@"
}
trade(){
  evidence trade "$1" i | python3 -c '
import json,sys
p=json.load(sys.stdin)
assert p["scope"]=="synthetic-preview" and p["tenant_id"]=="preview"
assert p["auction_id"]==sys.argv[1] and p["impression_id"]=="i" and p["observed_at"]
assert not any(k in json.dumps(p) for k in ("authorization_id","token_digest","payload_sha256"))
state=sys.argv[2]
if state=="missing":
    assert not p["found"] and all(p[k] is None for k in ("claim","resolution","decision","reservation","authorization","impression","journal"))
else:
    assert p["found"] and p["claim"]["generation"]=="1"
    assert p["decision"]["price_micro_cpm"]=="101" and p["decision"]["currency"]=="USD"
    assert p["reservation"]["state"]==state and p["reservation"]["amount_nano"]=="101"
    assert p["authorization"]["config_version"]==p["decision"]["config_version"]
    assert p["resolution"] is None
    if state=="consumed":
        assert p["impression"]["event_id"]=="event-"+sys.argv[1]
        j=p["journal"]
        assert (j["amount_nano"],j["fee_nano"],j["publisher_nano"])==("101","15","86")
        assert j["event_id"]==p["impression"]["event_id"] and j["publisher_id"]=="pub"
    else:
        assert p["impression"] is None and p["journal"] is None
' "$1" "$2"
}

compose build dsp
compose up -d --wait --wait-timeout 120 --no-build db config dsp policy reclaimer
compose run --rm -T --no-deps configure
client ready
if [[ "${ADTECH_BROWSER_TEST:-0}" == 1 ]]; then
  compose up -d --no-build console
  # Query only network/port metadata; never dump container environments.
  cid=$(compose ps -q console)
  [[ -n "$cid" ]]
  [[ "$(docker inspect --format '{{(index (index .NetworkSettings.Ports "8787/tcp") 0).HostIp}}' "$cid")" == 127.0.0.1 ]]
  [[ "$(docker inspect --format '{{len .NetworkSettings.Networks}}' "$cid")" == 1 ]]
  [[ "$(docker inspect --format '{{range $key,$value := .NetworkSettings.Networks}}{{$key}}{{end}}' "$cid")" == "${COMPOSE_PROJECT_NAME}_console_private" ]]
  for service in db config dsp policy reclaimer; do
    [[ -z "$(docker inspect --format '{{range $port,$bindings := .HostConfig.PortBindings}}{{range $bindings}}{{.HostPort}}{{end}}{{end}}' "$(compose ps -q "$service")")" ]]
  done
  for _ in $(seq 1 30); do
    if curl --fail --silent --max-time 2 http://127.0.0.1:8787/ >/dev/null; then break; fi
    sleep 1
  done
  python3 tests/smoke/campaign_console_contract.py
  browser_check initial
fi
budget 0 0 100000
trade evidence-paid missing
grant=$(client authorize-race evidence-paid)
[[ "$grant" =~ ^[a-f0-9-]{36}$ ]]
budget 101 0 99899
trade evidence-paid reserved
browser_check reserved
occurred=$(sql "SELECT to_char(issued_at AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS.US') FROM adtech_budget.delivery_authorization WHERE tenant_id='preview' AND auction_id='evidence-paid'")
occurred=$(python3 -c 'import sys; a,b=sys.argv[1].split("."); b=b.rstrip("0"); print(a+("."+b if b else "")+"Z")' "$occurred")
client bill "$grant" "$occurred" evidence-paid
budget 0 101 99899
trade evidence-paid consumed
browser_check consumed
compose restart policy
client ready
budget 0 101 99899
trade evidence-paid consumed
# The independent reclaimer must release an unbilled authorization. Do not
# alter its expiry or reservation in SQL; observe the actual worker outcome.
client expire
for _ in $(seq 1 90); do
  state=$(sql "SELECT state FROM adtech_budget.reservation WHERE tenant_id='preview' AND auction_id='expires' AND impression_id='i'")
  if [[ "$state" == released ]]; then break; fi
  sleep 1
done
[[ "$state" == released ]]
budget 0 101 99899
trade expires released
browser_check released
# Database restart must preserve both paid and released evidence.
compose restart db
compose up -d --wait --wait-timeout 120 --no-build db
compose restart policy
client ready
budget 0 101 99899
trade evidence-paid consumed
trade expires released
[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 1 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations WHERE tenant_id='preview'")" == 0 ]]
if [[ "${ADTECH_BROWSER_TEST:-0}" == 1 ]]; then
  compose stop db
  browser_check unavailable
  compose up -d --wait --wait-timeout 120 --no-build db
  browser_check recovered
  campaign_check
fi
echo 'PASS: real signed synthetic trade, read-only budget and trade evidence, exact replay, automatic expiry release and policy/database restart'
