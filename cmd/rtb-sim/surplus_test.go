package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestMarketSurplusExperimentCLI(t *testing.T) {
	var out, stderr bytes.Buffer
	args := []string{
		"-scenario-version", simulator.ContextVersion,
		"-requests", "5000",
		"-budget-nano", "3000000000",
		"-market-validation-seed", "101",
		"-market-eval-seed", "202",
		"-market-surplus",
	}
	if code := run(args, nil, &out, &stderr); code != 0 {
		t.Fatalf("market-surplus experiment failed: %d %s", code, stderr.String())
	}
	var got simulator.MarketSurplusExperiment
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != simulator.MarketSurplusExperimentVersion ||
		got.Base.Validation.Seed != 101 || got.Base.Evaluation.Seed != 202 ||
		got.Validation.WinMetrics.N == 0 || got.Evaluation.WinMetrics.N == 0 {
		t.Fatalf("unexpected market-surplus report: %+v", got)
	}
}

func TestMarketSurplusCLIRejectsIncompleteAndMixedModes(t *testing.T) {
	for _, args := range [][]string{
		{"-market-surplus"},
		{"-market-surplus", "-market-validation-seed", "101"},
		{"-market-surplus", "-market-eval-seed", "202"},
		{"-market-surplus", "-market-validation-seed", "101", "-market-eval-seed", "101"},
		{"-market-surplus", "-market-validation-seed", "101", "-market-eval-seed", "202", "-bid-eval-seed", "43"},
		{"-market-surplus", "-market-validation-seed", "101", "-market-eval-seed", "202", "-dataset-strategy", "fixed-v1"},
		{"-market-surplus", "-market-validation-seed", "101", "-market-eval-seed", "202", "-holdout-seed", "44"},
	} {
		var out, stderr bytes.Buffer
		if code := run(args, nil, &out, &stderr); code == 0 || out.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("invalid market-surplus invocation accepted: %v", args)
		}
	}
}
