package predict

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

func TestArtifactRoundTrip(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(ds)
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewArtifact(report)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeArtifact(a)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := DecodeArtifact(raw)
	if err != nil || loaded != a {
		t.Fatal("round trip", err)
	}
	for _, row := range ds.Splits[2].Rows {
		x, _ := features(row)
		got, err := loaded.Score(Context{row.Device, row.Placement, row.Category})
		if err != nil || got.CTR != probability(report.CTR.Model.Weights, x) || got.CVR != probability(report.CVR.Model.Weights, x) || got.Joint != got.CTR*got.CVR {
			t.Fatal("score drift", got, err)
		}
	}
	if _, err := loaded.Score(Context{"unknown", "feed", "grocery"}); err == nil {
		t.Fatal("unknown context accepted")
	}
	if _, err := DecodeArtifact(append(raw, []byte(`{}`)...)); err == nil {
		t.Fatal("trailing object accepted")
	}
	if _, err := DecodeArtifact(bytes.Replace(raw, []byte(`"version":`), []byte(`"unknown":0,"version":`), 1)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := DecodeArtifact(bytes.Replace(raw, []byte(`"version":`), []byte(`"version":"ad-model/v1","version":`), 1)); err == nil {
		t.Fatal("duplicate field accepted")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	delete(obj, "feature_schema")
	missing, _ := json.Marshal(obj)
	if _, err := DecodeArtifact(missing); err == nil {
		t.Fatal("missing field accepted")
	}
}

func TestArtifactInvalidParameters(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	r, err := Run(ds)
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewArtifact(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Artifact){
		func(a *Artifact) { a.Version = "other" },
		func(a *Artifact) { a.FeatureSchema = "other" },
		func(a *Artifact) { a.CTR.Weights[1] = math.NaN() },
		func(a *Artifact) { a.CVR.Weights[1] = math.Inf(1) },
		func(a *Artifact) { a.CVR.Weights[1] = 1e300 },
		func(a *Artifact) { a.CTR.Constant = 0 },
		func(a *Artifact) { a.TrainConfig.TestSeed = a.TrainConfig.TrainSeed },
	} {
		bad := a
		change(&bad)
		if _, err := EncodeArtifact(bad); err == nil {
			t.Fatal("invalid artifact encoded")
		}
		if _, err := bad.Score(Context{"mobile", "feed", "grocery"}); err == nil {
			t.Fatal("invalid artifact scored")
		}
	}
	if _, err := DecodeArtifact(make([]byte, MaxArtifactBytes+1)); err == nil {
		t.Fatal("oversized artifact accepted")
	}
}
