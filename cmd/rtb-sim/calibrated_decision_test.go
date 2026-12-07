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
