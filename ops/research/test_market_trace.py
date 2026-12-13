import copy
import unittest
from market_trace import diagnose


def fixture():
    spec = dict(name='market-price-up-early', market_multiplier_bps=20000,
                market_shock_start=0, market_shock_end_exclusive=8,
                video_last=False, feedback_delay_requests=0)
    config = dict(window_requests=2, update_interval_requests=2,
                  observation_delay_requests=0, min_eligible_bids=1,
                  scale_grid_bps=[10000, 20000])
    trace = [dict(completed_requests=i, observed_through_requests=i,
                  window_start_inclusive=i-2, eligible_bids=2, wins=1,
                  selected_scale_bps=s) for i,s in zip(range(2,16,2),
                  [20000,10000,20000,20000,10000,10000,10000])]
    return dict(spec=spec, censored_market=dict(config=config, trace=trace))


class MarketTraceTests(unittest.TestCase):
    def test_first_hit_is_not_sustained(self):
        phases = diagnose(fixture(), 16)['phases']
        self.assertEqual(phases[0]['first_hit_delay_requests'], 2)
        self.assertEqual(phases[0]['sustained_hit_delay_requests'], 6)
        self.assertEqual(phases[1]['first_hit_delay_requests'], 2)
        self.assertEqual(phases[1]['sustained_hit_delay_requests'], 2)

    def test_missing_and_wrong_prefix_rejected(self):
        for mutate in (lambda t:t.pop(1), lambda t:t[0].update(observed_through_requests=3),
                       lambda t:t[0].update(wins=3), lambda t:t[0].update(selected_scale_bps=123)):
            c=fixture(); mutate(c['censored_market']['trace'])
            with self.assertRaises(ValueError): diagnose(c,16)

    def test_no_hit_and_empty_phase_are_distinct(self):
        c=fixture()
        for p in c['censored_market']['trace']: p['selected_scale_bps']=10000
        phase=diagnose(c,16)['phases'][0]
        self.assertIsNone(phase['first_hit_delay_requests'])
        self.assertIsNone(phase['sustained_hit_delay_requests'])
        self.assertEqual(phase['checkpoints'],3)
        c['spec']['market_shock_end_exclusive']=1
        phase=diagnose(c,16)['phases'][0]
        self.assertEqual(phase['checkpoints'],0)
        self.assertIsNone(phase['first_hit_delay_requests'])

    def test_delay_never_observes_future(self):
        c=fixture(); c['spec']['feedback_delay_requests']=1
        c['censored_market']['config']['observation_delay_requests']=1
        trace=c['censored_market']['trace']; trace.pop(0)
        for p in trace:
            p['observed_through_requests']-=1; p['window_start_inclusive']-=1
        self.assertEqual(diagnose(c,16)['checkpoints'],6)
        trace[0]['observed_through_requests']+=1
        with self.assertRaises(ValueError): diagnose(c,16)

    def test_empty_trace_requires_array_or_go_null(self):
        c = fixture()
        # No window can finish before the terminal request in this case.
        c["censored_market"]["config"]["window_requests"] = 16
        for valid in (None, []):
            c["censored_market"]["trace"] = valid
            self.assertEqual(diagnose(c, 16)["checkpoints"], 0)
        for invalid in (False, 0, "", {}):
            with self.subTest(trace=invalid):
                c["censored_market"]["trace"] = invalid
                with self.assertRaises(ValueError):
                    diagnose(c, 16)
