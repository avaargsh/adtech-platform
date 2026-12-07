package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/bidpolicy"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func TestOfflineBidCLIConnectsArtifactToPolicy(t *testing.T) {
	var out, diag bytes.Buffer
	if run([]string{"-mode", "artifact"}, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-mode", "bid", "-artifact", path, "-device", "mobile",
		"-placement", "feed", "-category", "grocery", "-conversion-value-nano", "1000000000",
		"-max-bid-micro-cpm", "1000000000", "-remaining-nano", "1000000000", "-floor-micro-cpm", "0"}
	out.Reset()
	if run(args, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	var got struct {
		Scores   predict.Scores `json:"scores"`
		Decision bidpolicy.Decision `json:"decision"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil { t.Fatal(err) }
	a, err := predict.DecodeArtifact(raw)
	if err != nil {
		t.Fatal(err)
	}
	scores, err := a.Score(predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"})
	if err != nil || got.Scores != scores {
		t.Fatalf("scores mismatch: %+v %+v %v", got.Scores, scores, err)
	}
	want, err := bidpolicy.ProposeScores(scores, 1_000_000_000, 1_000_000_000, 1_000_000_000, 0)
	if err != nil || got.Decision != want {
		t.Fatalf("decision mismatch: %+v %+v %v", got.Decision, want, err)
	}
}

func TestOfflineBidCLIRejectsMissingAndInvalidPolicyInputs(t *testing.T) {
	var out, diag bytes.Buffer
	if run([]string{"-mode", "artifact"}, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-mode", "bid"},
		{"-mode", "bid", "-artifact", path, "-device", "mobile", "-placement", "feed", "-category", "grocery"},
		{"-mode", "bid", "-artifact", path, "-device", "mobile", "-placement", "feed", "-category", "grocery",
			"-conversion-value-nano", "0", "-max-bid-micro-cpm", "1", "-remaining-nano", "1"},
	} {
		out.Reset()
		diag.Reset()
		if run(args, &out, &diag) == 0 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("invalid bid CLI accepted: %v", args)
		}
	}
}
