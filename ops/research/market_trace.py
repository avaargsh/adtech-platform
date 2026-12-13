"""Describe frozen synthetic market traces; never fit or select a policy."""
import argparse
import json
from pathlib import Path


def integer(value, low, high):
    if type(value) is not int or not low <= value <= high:
        raise ValueError('invalid integer trace field')
    return value


def diagnose(case, requests):
    requests = integer(requests, 1, 10000)
    spec, market = case['spec'], case['censored_market']
    cfg = market['config']
    window = integer(cfg['window_requests'], 1, 10000)
    interval = integer(cfg['update_interval_requests'], 1, 10000)
    delay = integer(cfg['observation_delay_requests'], 0, 10000)
    minimum = integer(cfg['min_eligible_bids'], 1, 10000)
    if delay != integer(spec['feedback_delay_requests'], 0, 10000):
        raise ValueError('observation delay mismatch')
    grid = cfg['scale_grid_bps']
    if not isinstance(grid, list) or not grid or any(type(v) is not int or v <= 0 for v in grid) or grid != sorted(set(grid)) or 10000 not in grid:
        raise ValueError('invalid scale grid')
    start = integer(spec['market_shock_start'], 0, requests)
    end = integer(spec['market_shock_end_exclusive'], start, requests)
    multiplier = integer(spec['market_multiplier_bps'], 10000, 20000)
    trace = market['trace']
    # Go serializes a nil observation slice as null. Other falsy JSON
    # values are corrupt evidence, not an empty trace.
    if trace is None:
        trace = []
    if not isinstance(trace, list) or any(not isinstance(p, dict) for p in trace):
        raise ValueError('invalid observation trace')
    expected = list(range(((window + delay + interval - 1) // interval) * interval, requests, interval))
    if [p['completed_requests'] for p in trace] != expected:
        raise ValueError('incomplete or unordered checkpoints')
    for p, completed in zip(trace, expected):
        integer(p['completed_requests'], 0, requests-1)
        through = completed - delay
        if (integer(p['observed_through_requests'], 0, completed) != through or
                integer(p['window_start_inclusive'], 0, through) != through-window):
            raise ValueError('wrong observation prefix')
        eligible = integer(p['eligible_bids'], 0, window)
        integer(p['wins'], 0, eligible)
        scale = integer(p['selected_scale_bps'], 1, max(grid))
        if scale not in grid or (eligible < minimum and scale != 10000):
            raise ValueError('invalid selected scale or sparse fallback')
    phases = [(0, requests, 10000)] if start == end or multiplier == 10000 else [
        (lo, hi, target) for lo, hi, target in ((0,start,10000),(start,end,multiplier),(end,requests,10000)) if lo < hi]
    rows = []
    for lo, hi, target in phases:
        points = [p for p in trace if lo <= p['completed_requests'] < hi]
        hits = [p['selected_scale_bps'] == target for p in points]
        first = next((p['completed_requests']-lo for p, hit in zip(points,hits) if hit), None)
        sustained = None
        for p, hit in reversed(list(zip(points,hits))):
            if not hit:
                break
            sustained = p['completed_requests']-lo
        rows.append(dict(start_requests=lo, end_requests_exclusive=hi, target_scale_bps=target,
                         checkpoints=len(points), correct_checkpoints=sum(hits),
                         sparse_checkpoints=sum(p['eligible_bids'] < minimum for p in points),
                         scale_changes=sum(a['selected_scale_bps'] != b['selected_scale_bps'] for a,b in zip(points,points[1:])),
                         first_hit_delay_requests=first, sustained_hit_delay_requests=sustained))
    return dict(scenario=spec['name'], checkpoints=len(trace), phases=rows)


def report(raw):
    if raw['version'] != 'rtb-frozen-budget-replay/v1' or raw['non_billable'] is not True:
        raise ValueError('not a non-billable frozen replay')
    return dict(schema='synthetic-market-trace/v1', non_billable=True,
                evaluation_seed=raw['decision']['evaluation']['seed'],
                cases=[diagnose(c,raw['config']['requests']) for c in raw['decision']['stress']['cases']])


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('replay', type=Path)
    args = parser.parse_args()
    print(json.dumps(report(json.loads(args.replay.read_text())), sort_keys=True, indent=2))
