package predict

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const (
	FrozenModelReleaseVersion = "rtb-frozen-model-release/v1"
	FrozenReleasePolicyVersion = "rtb-stability-review/v1"
	FrozenScorerBehaviorVersion = "rtb-frozen-scorer/v1"
	MaxFrozenReleaseEvidenceBytes = 16 << 20
	MaxFrozenReleaseManifestBytes = 64 << 10
)

// FrozenReleasePolicy must be supplied independently by the offline reviewer.
// This version proposes strict matched-spend non-regression checks for the
// bounded stability controller; it is not a production activation policy.
type FrozenReleasePolicy struct {
	Version string `json:"version"`
	Config simulator.Config `json:"config"`
	PolicySeed uint64 `json:"policy_seed"`
	EvaluationSeed uint64 `json:"evaluation_seed"`
}

type FrozenReleaseCheck struct {
	Name string `json:"name"`
	Comparison simulator.SpendComparison `json:"comparison"`
	Passed bool `json:"passed"`
}

type FrozenModelRelease struct {
	Version string `json:"version"`
	NonBillable bool `json:"non_billable"`
	Status string `json:"status"`
	BundleSHA256 string `json:"bundle_sha256"`
	EvidenceSHA256 string `json:"evidence_sha256"`
	ModelSHA256 string `json:"model_sha256"`
	CalibrationSHA256 string `json:"calibration_sha256"`
	GateSHA256 string `json:"gate_sha256"`
	FeatureSchema string `json:"feature_schema"`
	ScorerBehavior string `json:"scorer_behavior"`
	Method CalibrationMethod `json:"method"`
	Policy FrozenReleasePolicy `json:"policy"`
	Checks []FrozenReleaseCheck `json:"checks"`
}

func frozenReleaseDigest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// Identity is a content identifier only. It does not attest approval,
// authentic provenance, worker adoption, or serving authorization.
func (m FrozenModelRelease) Identity() string {
	raw, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return frozenReleaseDigest(raw)
}

func frozenReleaseCheck(name string, c simulator.SpendComparison, extra bool) FrozenReleaseCheck {
	return FrozenReleaseCheck{Name: name, Comparison: c,
		Passed: extra && c.Comparable && c.ConversionDelta != nil && *c.ConversionDelta >= 0}
}

// CompileFrozenModelRelease replays the existing bounded stress experiment
// to verify all supplied evaluation bytes (apart from JSON whitespace).
// It neither fits the response model nor changes the calibration choice.
// The manifest also binds exact input bytes, including their whitespace.
func CompileFrozenModelRelease(bundle, evidence []byte, policy FrozenReleasePolicy) (FrozenModelRelease, error) {
	if policy.Version != FrozenReleasePolicyVersion || len(evidence) == 0 ||
		len(evidence) > MaxFrozenReleaseEvidenceBytes {
		return FrozenModelRelease{}, fmt.Errorf("invalid frozen release policy or evidence bounds")
	}
	b, err := DecodeFrozenRTBBundle(bundle)
	if err != nil {
		return FrozenModelRelease{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, evidence); err != nil {
		return FrozenModelRelease{}, err
	}
	r, err := RunFrozenRTBBudgetReplay(policy.Config, bundle, policy.PolicySeed, policy.EvaluationSeed, true)
	if err != nil {
		return FrozenModelRelease{}, err
	}
	expected, err := json.Marshal(r)
	if err != nil {
		return FrozenModelRelease{}, err
	}
	if !bytes.Equal(compact.Bytes(), expected) {
		return FrozenModelRelease{}, fmt.Errorf("evaluation does not match deterministic replay")
	}
	d := r.Decision
	if d.Stability == nil || d.Stress == nil || len(d.Stress.Cases) != 5 {
		return FrozenModelRelease{}, fmt.Errorf("incomplete stability evidence")
	}
	m := FrozenModelRelease{
		Version: FrozenModelReleaseVersion, NonBillable: true,
		Status: "ELIGIBLE_FOR_REVIEW", BundleSHA256: frozenReleaseDigest(bundle),
		EvidenceSHA256: frozenReleaseDigest(evidence), ModelSHA256: b.Artifact.ModelSHA256,
		CalibrationSHA256: b.Artifact.CalibrationSHA256, GateSHA256: b.Gate.SHA256,
		FeatureSchema: b.Artifact.FeatureSchema, ScorerBehavior: FrozenScorerBehaviorVersion,
		Method: b.Gate.Selected, Policy: policy,
	}
	m.Checks = append(m.Checks, frozenReleaseCheck("ordinary-stability-vs-proportional",
		d.Stability.SpendComparisonToFeedback, d.Stability.EvaluationAssessment.Passed))
	for _, c := range d.Stress.Cases {
		m.Checks = append(m.Checks, frozenReleaseCheck(c.Spec.Name, c.BoundedVsFixed, true))
	}
	for _, check := range m.Checks {
		if !check.Passed {
			m.Status = "HOLD"
		}
	}
	return m, nil
}

// RestoreFrozenModelRelease requires an independently supplied expected
// manifest identity and policy. Recompile offline and compare exact bytes.
// This verifies research evidence only; no scorer or runtime is activated.
func RestoreFrozenModelRelease(expectedID string, manifest, bundle, evidence []byte, policy FrozenReleasePolicy) (FrozenModelRelease, error) {
	if len(expectedID) != 64 || len(manifest) == 0 || len(manifest) > MaxFrozenReleaseManifestBytes ||
		frozenReleaseDigest(manifest) != expectedID {
		return FrozenModelRelease{}, fmt.Errorf("release manifest identity mismatch")
	}
	m, err := CompileFrozenModelRelease(bundle, evidence, policy)
	if err != nil {
		return FrozenModelRelease{}, err
	}
	canonical, err := json.Marshal(m)
	if err != nil {
		return FrozenModelRelease{}, err
	}
	if !bytes.Equal(canonical, manifest) {
		return FrozenModelRelease{}, fmt.Errorf("release manifest does not match verified evidence")
	}
	return m, nil
}
