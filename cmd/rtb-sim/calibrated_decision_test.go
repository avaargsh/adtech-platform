package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestCalibratedDecisionCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "5000", "-budget-nano", "3000000000", "-market-validation-seed", "101", "-market-eval-seed", "202", "-calibrated-decision"}
	if code := run(args, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("CLI failed: %d %s", code, stderr.String())
	}
	var got predict.RTBDecisionExperiment
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != predict.RTBDecisionExperimentVersion || got.Artifact.Training.Seed != 42 || got.Holdout.Seed != 202 {
		t.Fatal("invalid CLI output")
	}
	for _, extra := range [][]string{{"-market-surplus"}, {"-bid-eval-seed", "8"}, {"-dataset-strategy", "fixed-v1"}, {"-holdout-seed", "7"}, {"-report-stdin"}} {
		stdout.Reset()
		stderr.Reset()
		if code := run(append(append([]string{}, args...), extra...), nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
			t.Fatal("mixed mode accepted", extra)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-calibrated-decision"}, nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
		t.Fatal("missing seeds accepted")
	}
}

func TestGatedDecisionCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "5000", "-budget-nano", "3000000000", "-market-validation-seed", "101", "-market-eval-seed", "801", "-calibrated-decision", "-calibration-selection-seeds", "701,702"}
	if code := run(args, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("gated decision CLI failed: %d %s", code, stderr.String())
	}
	var got predict.RTBGatedDecisionExperiment
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != predict.RTBGatedDecisionVersion || got.Gate.SHA256 == "" || got.Gate.ModelSHA256 != got.Artifact.ModelSHA256 || got.Holdout.Seed != 801 || len(got.Gate.Selection) != 2 {
		t.Fatal("invalid gate report")
	}
	for _, bad := range []string{"", "701", "701,701", "101,702", "701,801", "701,invalid"} {
		stdout.Reset()
		stderr.Reset()
		mixed := append(append([]string{}, args[:len(args)-1]...), bad)
		if code := run(mixed, nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
			t.Fatal("invalid selection accepted", bad)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-calibration-selection-seeds", "701,702"}, nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 {
		t.Fatal("selection flags accepted without calibrated mode")
	}
}
