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
