package predict

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestFrozenRTBBundle(t *testing.T) {
	cfg := decisionConfig()
	cfg.Requests = 5000
	b, err := FitFrozenRTBBundle(cfg, 101, []uint64{701, 702})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeFrozenRTBBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeFrozenRTBBundle(raw)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := EncodeFrozenRTBBundle(decoded)
	if err != nil || !bytes.Equal(raw, replay) {
		t.Fatal("canonical replay failed", err)
	}
	s, err := NewFrozenRTBScorer(decoded)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := b.Gate.scorer(b.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	f := simulator.PrebidFeatures{Context: simulator.ObservableContext{Placement: "banner", Device: "mobile"}, FloorMicroCPM: 1000000}
	p, err := s.Score(f)
	if err != nil {
		t.Fatal(err)
	}
	ctr, cvr, err := legacy(f)
	if err != nil || p.CTRBPS != ctr || p.CVRBPS != cvr ||
		p.Method != b.Gate.Selected || p.GateSHA256 != b.Gate.SHA256 ||
		p.ModelSHA256 != b.Artifact.ModelSHA256 || p.CalibrationSHA256 != b.Artifact.CalibrationSHA256 ||
		p.CTRBPS != int64(math.Floor(p.CTR*10000)) || p.CVRBPS != int64(math.Floor(p.CVR*10000)) ||
		p.Joint != p.CTR*p.CVR {
		t.Fatal(p, err)
	}
	decoded.Gate.IsotonicCTR[0].Probability = 0
	decoded.Gate.Selected = CalibrationIdentity
	decoded.Artifact.CTR.Weights[0]++
	if got, err := s.Score(f); err != nil || got != p {
		t.Fatal("scorer changed after input mutation", got, err)
	}
	f.Context.Device = "unknown"
	if _, err := s.Score(f); err == nil {
		t.Fatal("unknown feature accepted")
	}
	if _, err := (FrozenRTBScorer{}).Score(f); err == nil {
		t.Fatal("uninitialized scorer accepted")
	}
	// Recomputed digests cannot authorize a different choice than the
	// existing selection metrics permit.
	inconsistent, err := DecodeFrozenRTBBundle(raw)
	if err != nil {
		t.Fatal(err)
	}
	inconsistent.Gate.Selected = CalibrationIdentity
	if b.Gate.Selected == CalibrationIdentity {
		inconsistent.Gate.Selected = CalibrationPlatt
	}
	inconsistent.Gate.SHA256, err = inconsistent.Gate.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EncodeFrozenRTBBundle(inconsistent); err == nil {
		t.Fatal("inconsistent gate choice accepted")
	}
	duplicate, err := DecodeFrozenRTBBundle(raw)
	if err != nil {
		t.Fatal(err)
	}
	duplicate.Gate.SelectionSources[1].SHA256 = duplicate.Gate.SelectionSources[0].SHA256
	duplicate.Gate.SHA256, err = duplicate.Gate.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EncodeFrozenRTBBundle(duplicate); err == nil {
		t.Fatal("duplicate selection rows accepted")
	}
	base, err := EncodeRTBCalibratedArtifact(b.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]byte{
		base,
		append([]byte(`{"unexpected":1,`), raw[1:]...),
		append([]byte(`{"version":"rtb-frozen-calibration-bundle/v1",`), raw[1:]...),
	} {
		if _, err := DecodeFrozenRTBBundle(invalid); err == nil {
			t.Fatal("incompatible or noncanonical JSON accepted")
		}
	}
	// A self-consistent gate fingerprint is not proof that its metric
	// evidence is numerically possible.
	for _, mutate := range []func(*Metrics){
		func(m *Metrics) { m.LogLoss = -1 },
		func(m *Metrics) { m.Brier = 1.1 },
		func(m *Metrics) { m.AUC = -0.1 },
		func(m *Metrics) { m.Calibration.ECE = -0.1 },
		func(m *Metrics) { m.Calibration.Bins[0].N++ },
	} {
		malformed, err := DecodeFrozenRTBBundle(raw)
		if err != nil {
			t.Fatal(err)
		}
		mutate(&malformed.Gate.Selection[0].Platt.CTR)
		malformed.Gate.Selected, malformed.Gate.Assessments = selectCalibration(malformed.Gate.Selection)
		malformed.Gate.SHA256, err = malformed.Gate.fingerprint()
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(malformed)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeFrozenRTBBundle(data); err == nil {
			t.Fatal("impossible selection metric accepted")
		}
	}
	b.Gate.ModelSHA256 = "bad"
	bad, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{bad, []byte("{}"), append(append([]byte(nil), raw...), []byte("{}")...), make([]byte, MaxFrozenRTBBundleBytes+1)} {
		if _, err := DecodeFrozenRTBBundle(data); err == nil {
			t.Fatal("invalid bundle accepted")
		}
	}
	if _, err := NewFrozenRTBScorer(b); err == nil {
		t.Fatal("mismatched binding accepted")
	}
}

func TestFrozenRTBBundleSeedBoundary(t *testing.T) {
	cfg := decisionConfig()
	for _, seeds := range [][]uint64{{101, 702}, {cfg.Seed, 702}, {701, 701}, {701}} {
		if _, err := FitFrozenRTBBundle(cfg, 101, seeds); err == nil {
			t.Fatal("invalid selection provenance", seeds)
		}
	}
}
