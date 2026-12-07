package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestRTBReportCLI(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 5000
	cfg.FixedBidMicroCPM = 850000
	cfg.BudgetNano = 10_000_000_000
	r, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "source.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	args := []string{"-mode", "rtb-report", "-rtb-source", path, "-rtb-strategy", "fixed-v1"}
	if run(args, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	var report predict.RTBReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Version != predict.RTBVersion || report.SourceSHA256 == "" || len(report.JointConversion) != 2 || report.Splits[2].Requests != 1000 {
		t.Fatal("missing RTB report data")
	}
	if _, err := predict.DecodeArtifact(out.Bytes()); err == nil {
		t.Fatal("RTB report accepted as incompatible context artifact")
	}
	// Modify a replay field but preserve canonical JSON: source replay must reject.
	r.ScenarioSHA256 = "tampered"
	raw, err = json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	diag.Reset()
	if run(args, &out, &diag) == 0 || out.Len() != 0 || diag.Len() == 0 {
		t.Fatal("tampered report accepted")
	}
}

func TestRTBReportCLIRejectsInvalidFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-mode", "rtb-report"},
		{"-mode", "rtb-report", "-rtb-source", "missing.json"},
		{"-mode", "rtb-report", "-rtb-source", "missing.json", "-rtb-strategy", "fixed-v1", "-artifact", "invalid"},
		{"-mode", "report", "-rtb-source", "missing.json"},
		{"-mode", "benchmark", "-rtb-strategy", "fixed-v1"},
		{"-mode", "rtb-report", "-rtb-source", "missing.json", "-rtb-strategy", "fixed-v1"},
	} {
		var out, diag bytes.Buffer
		if run(args, &out, &diag) == 0 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("invalid flags accepted: %v", args)
		}
	}
}
