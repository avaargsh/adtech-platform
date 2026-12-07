package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func artifactFile(t *testing.T) string {
	t.Helper()
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil { t.Fatal(err) }
	r, err := predict.Run(ds)
	if err != nil { t.Fatal(err) }
	c, err := predict.Calibrate(ds)
	if err != nil { t.Fatal(err) }
	a, err := predict.NewCalibratedArtifact(r, c)
	if err != nil { t.Fatal(err) }
	raw, err := predict.EncodeCalibratedArtifact(a)
	if err != nil { t.Fatal(err) }
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0600); err != nil { t.Fatal(err) }
	return path
}

func TestCLIProducesDeterministicRankedProposals(t *testing.T) {
	path := artifactFile(t)
	candidates := []addecision.Candidate{
		{ID: "z-small", Context: predict.Context{Device:"mobile", Placement:"feed", Category:"grocery"}, ConversionValueNano:100000, MaxBidMicroCPM:1000000000000, RemainingNano:1000000000000, FloorMicroCPM:1, ShadingBPS:10000},
		{ID: "a-large", Context: predict.Context{Device:"mobile", Placement:"feed", Category:"grocery"}, ConversionValueNano:1000000000, MaxBidMicroCPM:1000000000000, RemainingNano:1000000000000, FloorMicroCPM:1, ShadingBPS:10000},
	}
	input, err := json.Marshal(map[string]any{"candidates": candidates})
	if err != nil { t.Fatal(err) }
	var out, diag bytes.Buffer
	if code := run([]string{"-artifact", path}, bytes.NewReader(input), &out, &diag); code != 0 {
		t.Fatalf("run: %d %s", code, diag.String())
	}
	var got []addecision.Proposal
	if err := json.Unmarshal(out.Bytes(), &got); err != nil { t.Fatal(err) }
	if len(got) != 2 || got[0].Candidate.ID != "a-large" || got[1].Candidate.ID != "z-small" {
		t.Fatalf("unexpected ranking: %+v", got)
	}
}

func TestCLIRejectsMalformedOrInvalidInputWithoutOutput(t *testing.T) {
	path := artifactFile(t)
	for _, input := range []string{
		"{\"candidates\":[]}",
		"{\"candidates\":[],\"unknown\":true}",
		"{\"candidates\":[]} {}",
		"{\"candidates\":[{\"id\":\"x\",\"context\":{\"device\":\"mobile\",\"placement\":\"feed\",\"category\":\"grocery\"},\"conversion_value_nano\":1,\"max_bid_micro_cpm\":1,\"remaining_nano\":1,\"floor_micro_cpm\":0,\"shading_bps\":10000},{\"id\":\"x\",\"context\":{\"device\":\"mobile\",\"placement\":\"feed\",\"category\":\"grocery\"},\"conversion_value_nano\":1,\"max_bid_micro_cpm\":1,\"remaining_nano\":1,\"floor_micro_cpm\":0,\"shading_bps\":10000}]}",
	} {
		var out, diag bytes.Buffer
		if code := run([]string{"-artifact", path}, bytes.NewBufferString(input), &out, &diag); code == 0 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("invalid input accepted: %s", input)
		}
	}
}

func TestCLIRejectsOversizedRequestWithoutOutput(t *testing.T) {
	path := artifactFile(t)
	input := bytes.NewReader(bytes.Repeat([]byte(" "), maxRequestBytes+1))
	var out, diag bytes.Buffer
	if code := run([]string{"-artifact", path}, input, &out, &diag); code == 0 || out.Len() != 0 || diag.Len() == 0 {
		t.Fatalf("oversized request accepted: code=%d output=%d diagnostics=%q", code, out.Len(), diag.String())
	}
}


func TestCLIRejectsDuplicateJSONKeysWithoutOutput(t *testing.T) {
	path := artifactFile(t)
	candidate := `{"id":"x","context":{"device":"mobile","placement":"feed","category":"grocery"},"conversion_value_nano":1000000000,"max_bid_micro_cpm":1000000000,"remaining_nano":1000000000,"floor_micro_cpm":1,"shading_bps":10000}`
	inputs := []string{
		`{"candidates":[],"candidates":[` + candidate + `]}`,
		`{"candidates":[{"id":"ignored","id":"x","context":{"device":"mobile","placement":"feed","category":"grocery"},"conversion_value_nano":1000000000,"max_bid_micro_cpm":1000000000,"remaining_nano":1000000000,"floor_micro_cpm":1,"shading_bps":10000}]}`,
		`{"candidates":[{"id":"x","context":{"device":"desktop","device":"mobile","placement":"feed","category":"grocery"},"conversion_value_nano":1000000000,"max_bid_micro_cpm":1000000000,"remaining_nano":1000000000,"floor_micro_cpm":1,"shading_bps":10000}]}`,
	}
	for _, input := range inputs {
		var out, diag bytes.Buffer
		if code := run([]string{"-artifact", path}, bytes.NewBufferString(input), &out, &diag); code == 0 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("duplicate JSON key accepted: %s", input)
		}
	}
}

func TestCLIRejectsCaseAliasedJSONKeysWithoutOutput(t *testing.T) {
	path := artifactFile(t)
	candidate := `{"id":"x","context":{"device":"mobile","placement":"feed","category":"grocery"},"conversion_value_nano":1000000000,"max_bid_micro_cpm":1000000000,"remaining_nano":1000000000,"floor_micro_cpm":1,"shading_bps":10000}`
	inputs := map[string]string{
		"top level alias": `{"CANDIDATES":[],"candidates":[` + candidate + `]}`,
		"candidate alias": `{"candidates":[{"ID":"ignored",` + candidate[1:] + `]}`,
		"context alias": `{"candidates":[` + strings.Replace(candidate, `"device":"mobile"`, `"DEVICE":"desktop","device":"mobile"`, 1) + `]}`,
		"budget alias": `{"candidates":[` + strings.Replace(candidate, `"remaining_nano":1000000000`, `"REMAINING_NANO":0,"remaining_nano":1000000000`, 1) + `]}`,
		"single alias": `{"CANDIDATES":[` + candidate + `]}`,
		"escaped case alias": `{"candidates":[` + strings.Replace(candidate, `"id":"x"`, `"\u0049D":"ignored","id":"x"`, 1) + `]}`,
		"escaped duplicate": `{"candidates":[` + strings.Replace(candidate, `"id":"x"`, `"\u0069d":"ignored","id":"x"`, 1) + `]}`,
		"unicode fold alias": `{"candidates":[` + strings.Replace(candidate, `"shading_bps":10000`, `"ſhading_bps":0,"shading_bps":10000`, 1) + `]}`,
	}
	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			var out, diag bytes.Buffer
			if code := run([]string{"-artifact", path}, bytes.NewBufferString(input), &out, &diag); code == 0 || out.Len() != 0 || diag.Len() == 0 {
				t.Fatalf("aliased JSON key accepted: code=%d output=%d diagnostics=%q", code, out.Len(), diag.String())
			}
		})
	}
}
