package predict

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestFrozenReleaseEvidence(t *testing.T) {
	cfg := decisionConfig()
	b, err := FitFrozenRTBBundle(cfg, 101, []uint64{701, 702})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeFrozenRTBBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	policy := FrozenReleasePolicy{
		Version: FrozenReleasePolicyVersion, Config: cfg,
		PolicySeed: 703, EvaluationSeed: 801,
	}
	report, err := RunFrozenRTBBudgetReplay(cfg, raw, 703, 801, true)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	m, err := CompileFrozenModelRelease(raw, evidence, policy)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != FrozenModelReleaseVersion || m.Status != "HOLD" ||
		!m.NonBillable || m.ModelSHA256 != b.Artifact.ModelSHA256 ||
		m.GateSHA256 != b.Gate.SHA256 || m.Policy != policy ||
		m.Method != b.Gate.Selected || len(m.Checks) != 6 {
		t.Fatal(m)
	}
	canonical, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	id := m.Identity()
	restored, err := RestoreFrozenModelRelease(id, canonical, raw, evidence, policy)
	if err != nil || restored.Identity() != id {
		t.Fatal("release restore", err)
	}
	if _, err := RestoreFrozenModelRelease("wrong", canonical, raw, evidence, policy); err == nil {
		t.Fatal("unexpected identity accepted")
	}
	changed := append([]byte(nil), raw...)
	changed = append(changed, '\n')
	if _, err := RestoreFrozenModelRelease(id, canonical, changed, evidence, policy); err == nil {
		t.Fatal("changed bundle bytes accepted")
	}
	if _, err := RestoreFrozenModelRelease(id, append(canonical, '\n'), raw, evidence, policy); err == nil {
		t.Fatal("noncanonical manifest accepted")
	}
	report.Decision.Stress.Cases[0].Bounded.Feedback.Result.Summary.Conversions++
	tampered, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]byte{nil, []byte("{}"), tampered, append(evidence, []byte("{}")...)} {
		if _, err := CompileFrozenModelRelease(raw, invalid, policy); err == nil {
			t.Fatal("invalid evaluation accepted")
		}
	}
	other := policy
	other.EvaluationSeed = 802
	if _, err := CompileFrozenModelRelease(raw, evidence, other); err == nil {
		t.Fatal("holdout mismatch accepted")
	}
	other = policy
	other.Version = "unsupported"
	if _, err := CompileFrozenModelRelease(raw, evidence, other); err == nil {
		t.Fatal("unsupported policy accepted")
	}
	again, err := CompileFrozenModelRelease(raw, evidence, policy)
	replay, marshalErr := json.Marshal(again)
	if err != nil || marshalErr != nil || !bytes.Equal(canonical, replay) {
		t.Fatal("nondeterministic manifest", err, marshalErr)
	}
}

func TestFrozenReleaseCheckFailsClosed(t *testing.T) {
	positive, zero, negative := 1, 0, -1
	for _, tc := range []struct {
		name string
		comparison simulator.SpendComparison
		extra bool
		want bool
	}{
		{"positive", simulator.SpendComparison{Comparable: true, ConversionDelta: &positive}, true, true},
		{"equal", simulator.SpendComparison{Comparable: true, ConversionDelta: &zero}, true, true},
		{"regression", simulator.SpendComparison{Comparable: true, ConversionDelta: &negative}, true, false},
		{"missing delta", simulator.SpendComparison{Comparable: true}, true, false},
		{"unmatched spend", simulator.SpendComparison{ConversionDelta: &positive}, true, false},
		{"failed assessment", simulator.SpendComparison{Comparable: true, ConversionDelta: &positive}, false, false},
	} {
		if got := frozenReleaseCheck(tc.name, tc.comparison, tc.extra); got.Passed != tc.want {
			t.Fatal(tc.name, got)
		}
	}
}
