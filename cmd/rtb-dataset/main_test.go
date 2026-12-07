package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/datasets"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestCLIExportAndReject(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.Requests = 100
	r, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.MarshalIndent(r, "", "  ")
	var a, b, stderr bytes.Buffer
	args := []string{"-strategy", "fixed-v1"}
	if code := run(args, bytes.NewReader(raw), &a, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if code := run(args, bytes.NewReader(raw), &b, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("CLI output drift")
	}
	var dataset datasets.Dataset
	if err := json.Unmarshal(a.Bytes(), &dataset); err != nil || len(dataset.Rows) != 100 || dataset.Manifest.Strategy != simulator.Fixed {
		t.Fatal("bad export", err)
	}
	for _, invalid := range [][]string{nil, {"-strategy", "both"}, {"-strategy", "fixed-v1", "extra"}} {
		a.Reset()
		stderr.Reset()
		if code := run(invalid, bytes.NewReader(raw), &a, &stderr); code == 0 || a.Len() != 0 || stderr.Len() == 0 {
			t.Fatal("invalid strategy emitted dataset")
		}
	}
	a.Reset()
	stderr.Reset()
	if code := run(args, strings.NewReader("{}"), &a, &stderr); code == 0 || a.Len() != 0 || stderr.Len() == 0 {
		t.Fatal("bad report emitted dataset")
	}
}
