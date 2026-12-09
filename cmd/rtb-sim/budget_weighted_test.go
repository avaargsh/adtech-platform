package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestBudgetWeightedCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "5000", "-budget-nano", "3000000000", "-market-validation-seed", "101", "-market-eval-seed", "202", "-budget-weighted"}
	if code := run(args, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("CLI failed: %d %s", code, stderr.String())
	}
	var got predict.RTBBudgetExperiment
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != predict.RTBBudgetExperimentVersion || got.Decision.Evaluation.Seed != 202 || got.Decision.SelectedCostWeightBPS <= 0 {
		t.Fatal("invalid report")
	}
	for _, extra := range [][]string{{"-calibrated-decision"}, {"-market-surplus"}, {"-bid-eval-seed", "8"}, {"-dataset-strategy", "fixed-v1"}, {"-holdout-seed", "7"}, {"-report-stdin"}} {
		stdout.Reset()
		stderr.Reset()
		if code := run(append(append([]string{}, args...), extra...), nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
			t.Fatal("mixed mode accepted", extra)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-budget-weighted"}, nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
		t.Fatal("missing seeds accepted")
	}
}

func TestGatedBudgetCLI(t *testing.T) {
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "5000", "-budget-nano", "3000000000", "-market-validation-seed", "101", "-market-eval-seed", "801", "-budget-weighted"}
	var stdout, stderr bytes.Buffer
	valid := append(append([]string{}, args...), "-calibration-selection-seeds", "701,702", "-budget-policy-validation-seed", "703")
	if code := run(valid, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("gated budget CLI: %d %s", code, stderr.String())
	}
	var got predict.RTBGatedBudgetExperiment
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != predict.RTBGatedBudgetVersion || got.Gate.ModelSHA256 != got.Artifact.ModelSHA256 || got.Decision.Feedback == nil || got.Decision.Stability == nil || len(got.Decision.Stability.ValidationCandidates) != 13 || got.Decision.Dual == nil || len(got.Decision.Dual.ValidationCandidates) != 10 || got.Decision.Ablation == nil || len(got.Decision.Ablation.Stages) != 5 || got.Decision.Validation.Seed != 703 {
		t.Fatal("invalid gated budget report")
	}
	for _, extra := range [][]string{
		{"-calibration-selection-seeds", "701,702"}, {"-budget-policy-validation-seed", "703"},
		{"-calibration-selection-seeds", "", "-budget-policy-validation-seed", "703"},
		{"-calibration-selection-seeds", "701,702", "-budget-policy-validation-seed", ""},
		{"-calibration-selection-seeds", "701,702", "-budget-policy-validation-seed", "701"},
		{"-calibration-selection-seeds", "701,702", "-budget-policy-validation-seed", "bad"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(append(append([]string{}, args...), extra...), nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
			t.Fatal("accepted invalid gate configuration", extra)
		}
	}
}

func TestBudgetStressCLI(t *testing.T) {
	for _, args := range [][]string{
		{"-budget-stress"},
		{"-budget-stress", "-budget-weighted", "-market-validation-seed", "101", "-market-eval-seed", "841"},
		{"-budget-stress", "-calibrated-decision", "-market-validation-seed", "101", "-market-eval-seed", "841", "-calibration-selection-seeds", "701,702"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
			t.Fatal("invalid stress mode accepted", args)
		}
	}
	var stdout, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "5000", "-budget-nano", "0", "-market-validation-seed", "101", "-market-eval-seed", "841", "-budget-weighted", "-calibration-selection-seeds", "701,702", "-budget-policy-validation-seed", "721", "-budget-stress"}
	if code := run(args, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("stress CLI: %d %s", code, stderr.String())
	}
	var got predict.RTBGatedBudgetExperiment
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Decision.Stress == nil || len(got.Decision.Stress.Cases) != 5 {
		t.Fatal("stress report missing")
	}
	for _, c := range got.Decision.Stress.Cases {
		if c.Assessment.Passed || c.Fixed.Summary.SpendNano != 0 || c.Proportional.Feedback.Result.Summary.SpendNano != 0 || c.Bounded.Feedback.Result.Summary.SpendNano != 0 ||
			c.Bounded.MaxUnobservedSpendNano != 0 {
			t.Fatal("zero cap or unattained comparison violated", c.Spec.Name)
		}
		drift := c.MarketDrift
		if drift == nil || drift.Version != simulator.BudgetMarketDriftVersion || drift.Config.ObservationDelay != c.Spec.FeedbackDelayRequests ||
			drift.Adaptive.Result.Summary.SpendNano != 0 || drift.Recovers99PercentAttainment ||
			drift.AdaptiveVsFrozen.Comparable || drift.Retains95PercentConversions || len(drift.Trace) == 0 {
			t.Fatal("invalid zero-cap market drift report", c.Spec.Name)
		}
		censored := c.CensoredMarket
		if censored == nil || censored.Version != simulator.BudgetCensoredMarketVersion ||
			censored.Config.ObservationDelay != c.Spec.FeedbackDelayRequests || censored.Adaptive.Result.Summary.SpendNano != 0 ||
			censored.Recovers99PercentAttainment || censored.VsFrozen.Comparable || censored.VsFullInformation.Comparable || len(censored.Trace) == 0 {
			t.Fatal("invalid zero-cap censored report", c.Spec.Name)
		}
		for _, cp := range censored.Trace {
			if cp.EligibleBids != 0 || cp.Wins != 0 || cp.SelectedScaleBPS != 10000 || len(cp.Scores) != 0 {
				t.Fatal("budget-blocked requests treated as losses", cp)
			}
		}
		if comp := c.DelayCompensation; comp != nil && (comp.Assessment.Passed || comp.Aligned.Feedback.Result.Summary.SpendNano != 0) {
			t.Fatal("zero cap falsely accepted delay compensation", c.Spec.Name)
		}
	}
}
