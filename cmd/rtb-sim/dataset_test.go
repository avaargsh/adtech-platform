package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestDatasetCLI(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := run([]string{"-requests", "5", "-budget-nano", "0", "-dataset-strategy", "fixed-v1"}, nil, &out, &stderr); code != 0 {
		t.Fatalf("export failed: %d %s", code, stderr.String())
	}
	var ds simulator.Dataset
	if err := json.Unmarshal(out.Bytes(), &ds); err != nil {
		t.Fatal(err)
	}
	if ds.Version != simulator.DatasetVersion || len(ds.Rows) != 5 || ds.Rows[0].Click != nil {
		t.Fatal("unexpected dataset", ds)
	}
	out.Reset()
	stderr.Reset()
	if code := run([]string{"-dataset-strategy", "invalid"}, nil, &out, &stderr); code == 0 || out.Len() != 0 {
		t.Fatal("invalid strategy produced output")
	}
}

func TestContextExperimentCLI(t *testing.T) {
	var out, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "10000", "-budget-nano", "10000000000", "-fixed-bid-micro-cpm", "900001", "-holdout-seed", "43"}
	if code := run(args, nil, &out, &stderr); code != 0 {
		t.Fatalf("experiment failed: %d %s", code, stderr.String())
	}
	var r simulator.ContextExperiment
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Version != simulator.ExperimentVersion || r.Holdout.Seed != 43 {
		t.Fatal("unexpected experiment")
	}
	for _, bad := range [][]string{
		{"-holdout-seed", "42"},
		{"-holdout-seed", "-1"},
		{"-holdout-seed", "43", "-dataset-strategy", "fixed-v1"},
		{"-scenario-version", simulator.ContextVersion, "-holdout-seed", "42"},
	} {
		out.Reset()
		stderr.Reset()
		if code := run(bad, nil, &out, &stderr); code == 0 || out.Len() != 0 {
			t.Fatal("invalid experiment produced output", bad)
		}
	}
}

func TestBidExperimentCLI(t *testing.T) {
	var out, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "5000", "-budget-nano", "10000000000", "-bid-eval-seed", "43"}
	if code := run(args, nil, &out, &stderr); code != 0 {
		t.Fatalf("experiment failed: %d %s", code, stderr.String())
	}
	// Decode only the contract metadata; the simulator unit tests cover
	// the complete decisions at 10,000 requests.
	var r struct {
		ExperimentVersion string           `json:"experiment_version"`
		Config            simulator.Config `json:"config"`
		Results           []struct {
			Strategy simulator.Strategy `json:"strategy"`
		} `json:"results"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.ExperimentVersion != simulator.BidExperimentVersion || r.Config.Seed != 43 || len(r.Results) != 4 {
		t.Fatal("unexpected bid experiment")
	}
	for _, bad := range [][]string{
		{"-bid-eval-seed", "-1"},
		{"-bid-eval-seed", "43", "-dataset-strategy", "fixed-v1"},
		{"-bid-eval-seed", "43", "-holdout-seed", "44"},
		{"-scenario-version", simulator.ContextVersion, "-bid-eval-seed", "42"},
		{"-bid-eval-seed", "43"},
	} {
		out.Reset()
		stderr.Reset()
		if code := run(bad, nil, &out, &stderr); code == 0 || out.Len() != 0 {
			t.Fatal("invalid bid experiment produced output", bad)
		}
	}
}

func TestReportStdinCLI(t *testing.T) {
	var report, direct, imported, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "10"}
	if code := run(args, nil, &report, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if code := run(append(args, "-dataset-strategy", "fixed-v1"), nil, &direct, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	flags := []string{"-report-stdin", "-dataset-strategy", "fixed-v1"}
	if code := run(flags, bytes.NewReader(report.Bytes()), &imported, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if !bytes.Equal(direct.Bytes(), imported.Bytes()) {
		t.Fatal("import and direct export drift")
	}
	for _, bad := range [][]string{
		{"-report-stdin"},
		{"-report-stdin", "-dataset-strategy", "fixed-v1", "-seed", "42"},
		{"-report-stdin", "-dataset-strategy", "fixed-v1", "-holdout-seed", "43"},
		{"-report-stdin", "-dataset-strategy", "fixed-v1", "-bid-eval-seed", "43"},
	} {
		imported.Reset()
		if code := run(bad, bytes.NewReader(report.Bytes()), &imported, &stderr); code == 0 || imported.Len() != 0 {
			t.Fatal("invalid mode accepted")
		}
	}
	imported.Reset()
	if code := run(flags, bytes.NewBufferString("{}"), &imported, &stderr); code == 0 || imported.Len() != 0 {
		t.Fatal("corrupt report accepted")
	}
}

func TestMarketExperimentCLI(t *testing.T) {
	var out, stderr bytes.Buffer
	args := []string{"-scenario-version", simulator.ContextVersion, "-requests", "5000", "-budget-nano", "3000000000", "-market-validation-seed", "101", "-market-eval-seed", "202"}
	if code := run(args, bytes.NewReader(nil), &out, &stderr); code != 0 {
		t.Fatalf("market experiment failed: %d %s", code, stderr.String())
	}
	var r simulator.MarketExperiment
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Version != simulator.MarketExperimentVersion || r.Validation.Seed != 101 || r.Evaluation.Seed != 202 || len(r.Results) != 3 {
		t.Fatal("unexpected market experiment")
	}
	for _, bad := range [][]string{
		{"-market-validation-seed", "101"},
		{"-market-eval-seed", "202"},
		{"-market-validation-seed", "-1", "-market-eval-seed", "202"},
		{"-market-validation-seed", "101", "-market-eval-seed", "202", "-bid-eval-seed", "43"},
		{"-market-validation-seed", "101", "-market-eval-seed", "202", "-dataset-strategy", "fixed-v1"},
		{"-scenario-version", simulator.ContextVersion, "-market-validation-seed", "101", "-market-eval-seed", "101"},
	} {
		out.Reset()
		stderr.Reset()
		if code := run(bad, bytes.NewReader(nil), &out, &stderr); code == 0 || out.Len() != 0 {
			t.Fatal("invalid market experiment produced output", bad)
		}
	}
}
