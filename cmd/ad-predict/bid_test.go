package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func TestOfflineProposalCLIConnectsCalibratedArtifactToPolicy(t *testing.T) {
	var out, diag bytes.Buffer
	if run([]string{"-mode", "calibrated-artifact"}, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	path := filepath.Join(t.TempDir(), "calibrated-model.json")
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-mode", "propose", "-artifact", path, "-candidate-id", "ad-1",
		"-device", "mobile", "-placement", "feed", "-category", "grocery",
		"-conversion-value-nano", "1000000000", "-max-bid-micro-cpm", "1000000000000",
		"-remaining-nano", "1000000000000", "-floor-micro-cpm", "1", "-shading-bps", "10000"}
	out.Reset()
	if run(args, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	var got addecision.Proposal
	if err := jsonUnmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil { t.Fatal(err) }
	a, err := predict.DecodeCalibratedArtifact(raw)
	if err != nil { t.Fatal(err) }
	want, err := addecision.Propose(a, addecision.Candidate{
		ID: "ad-1", Context: predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"},
		ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: 1_000_000_000_000,
		RemainingNano: 1_000_000_000_000, FloorMicroCPM: 1, ShadingBPS: 10_000,
	})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("proposal mismatch: got %+v want %+v err=%v", got, want, err)
	}
}

func TestOfflineProposalCLIRejectsMissingAndInvalidInputs(t *testing.T) {
	var out, diag bytes.Buffer
	if run([]string{"-mode", "calibrated-artifact"}, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	path := filepath.Join(t.TempDir(), "calibrated-model.json")
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil { t.Fatal(err) }
	for _, args := range [][]string{
		{"-mode", "propose"},
		{"-mode", "propose", "-artifact", path, "-candidate-id", "ad-1", "-device", "mobile", "-placement", "feed", "-category", "grocery"},
		{"-mode", "propose", "-artifact", path, "-candidate-id", "ad-1", "-device", "mobile", "-placement", "feed", "-category", "grocery",
			"-conversion-value-nano", "0", "-max-bid-micro-cpm", "1", "-remaining-nano", "1", "-floor-micro-cpm", "0"},
		{"-mode", "propose", "-artifact", path, "-candidate-id", "ad-1", "-device", "mobile", "-placement", "feed", "-category", "grocery",
			"-conversion-value-nano", "1", "-max-bid-micro-cpm", "1", "-remaining-nano", "1", "-floor-micro-cpm", "0", "-shading-bps", "10001"},
	} {
		out.Reset()
		diag.Reset()
		if run(args, &out, &diag) == 0 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("invalid proposal accepted: %v", args)
		}
	}
}

func jsonUnmarshal(raw []byte, value any) error {
	return json.Unmarshal(raw, value)
}
