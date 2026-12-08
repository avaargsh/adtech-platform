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

func TestCalibratedProposalCLI(t *testing.T) {
	var out, diag bytes.Buffer
	if run([]string{"-mode", "calibrated-artifact"}, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	path := filepath.Join(t.TempDir(), "calibrated-model.json")
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-mode", "propose", "-artifact", path, "-candidate-id", "ad-001",
		"-device", "mobile", "-placement", "feed", "-category", "grocery",
		"-conversion-value-nano", "1000000000", "-max-bid-micro-cpm", "1000000000000",
		"-remaining-nano", "1000000000000", "-floor-micro-cpm", "1", "-shading-bps", "8500"}
	out.Reset()
	if run(args, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	var got addecision.Proposal
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil { t.Fatal(err) }
	artifact, err := predict.DecodeCalibratedArtifact(raw)
	if err != nil { t.Fatal(err) }
	want, err := addecision.Propose(artifact, addecision.Candidate{
		ID: "ad-001",
		Context: predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"},
		ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: 1_000_000_000_000,
		RemainingNano: 1_000_000_000_000, FloorMicroCPM: 1, ShadingBPS: 8500,
	})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("proposal mismatch: got %+v, want %+v, err=%v", got, want, err)
	}
}

func TestCalibratedProposalCLIRejectsInvalidInputs(t *testing.T) {
	var out, diag bytes.Buffer
	if run([]string{"-mode", "calibrated-artifact"}, &out, &diag) != 0 {
		t.Fatal(diag.String())
	}
	calibratedPath := filepath.Join(t.TempDir(), "calibrated.json")
	if err := os.WriteFile(calibratedPath, out.Bytes(), 0600); err != nil { t.Fatal(err) }
	out.Reset()
	if run([]string{"-mode", "artifact"}, &out, &diag) != 0 { t.Fatal(diag.String()) }
	rawPath := filepath.Join(t.TempDir(), "raw.json")
	if err := os.WriteFile(rawPath, out.Bytes(), 0600); err != nil { t.Fatal(err) }

	valid := []string{"-mode", "propose", "-artifact", calibratedPath, "-candidate-id", "ad-001",
		"-device", "mobile", "-placement", "feed", "-category", "grocery",
		"-conversion-value-nano", "1000000000", "-max-bid-micro-cpm", "1000000000",
		"-remaining-nano", "1000000000", "-floor-micro-cpm", "0"}
	cases := [][]string{
		{"-mode", "propose"},
		append([]string{"-mode", "propose", "-artifact", calibratedPath}, valid[5:]...),
		append([]string(nil), valid[:len(valid)-2]...),
		append([]string{"-mode", "propose", "-artifact", rawPath}, valid[4:]...),
		append(append([]string(nil), valid...), "-shading-bps", "10001"),
	}
	for _, args := range cases {
		out.Reset()
		diag.Reset()
		if run(args, &out, &diag) == 0 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("invalid proposal input accepted: %v", args)
		}
	}
}
