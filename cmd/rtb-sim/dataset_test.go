package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestDatasetCLI(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := run([]string{"-requests", "5", "-budget-nano", "0", "-dataset-strategy", "fixed-v1"}, &out, &stderr); code != 0 {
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
	if code := run([]string{"-dataset-strategy", "invalid"}, &out, &stderr); code == 0 || out.Len() != 0 {
		t.Fatal("invalid strategy produced output")
	}
}
