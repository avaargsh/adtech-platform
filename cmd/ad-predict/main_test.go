package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func TestOfflineArtifactCLI(t *testing.T) {
	var out, diag bytes.Buffer
	if run([]string{"-mode", "artifact"}, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	raw := append([]byte(nil), out.Bytes()...)
	a, err := predict.DecodeArtifact(raw)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	args := []string{"-mode", "score", "-artifact", path, "-device", "mobile", "-placement", "feed", "-category", "grocery"}
	if run(args, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	var got predict.Scores
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want, err := a.Score(predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"})
	if err != nil || got != want {
		t.Fatalf("score mismatch: %+v %+v %v", got, want, err)
	}
	args[5] = "unknown"
	out.Reset()
	if run(args, &out, &diag) == 0 || out.Len() != 0 {
		t.Fatal("invalid context accepted")
	}
}

func TestInvalidCLIInputs(t *testing.T) {
	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid.json")
	large := filepath.Join(dir, "large.json")
	if err := os.WriteFile(invalid, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(large, bytes.Repeat([]byte(" "), predict.MaxArtifactBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-mode", "unknown"}, {"-mode", "score"}, {"unexpected"}, {"-artifact", invalid},
		{"-mode", "artifact", "-device", "mobile"},
		{"-mode", "score", "-artifact", invalid, "-device", "mobile", "-placement", "feed", "-category", "grocery"},
		{"-mode", "score", "-artifact", large, "-device", "mobile", "-placement", "feed", "-category", "grocery"},
		{"-mode", "score", "-artifact", filepath.Join(dir, "missing"), "-device", "mobile", "-placement", "feed", "-category", "grocery"},
	} {
		var out, diag bytes.Buffer
		if run(args, &out, &diag) == 0 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("invalid input accepted: %v", args)
		}
	}
}

func TestDefaultReportCLI(t *testing.T) {
	var out, diag bytes.Buffer
	if run(nil, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	var report predict.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Version != predict.Version {
		t.Fatalf("invalid report: %v", err)
	}
}
