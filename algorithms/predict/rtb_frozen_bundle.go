package predict

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const FrozenRTBBundleVersion = "rtb-frozen-calibration-bundle/v1"
const MaxFrozenRTBBundleBytes = 1 << 20
const MaxFrozenRTBSourceRows = 20000

// FrozenRTBBundle binds the response artifact to its offline selection gate.
// Digests establish internal consistency, not provenance authentication or
// permission to activate a model in a production or financial system.
type FrozenRTBBundle struct {
	Version  string                `json:"version"`
	Artifact RTBCalibratedArtifact `json:"artifact"`
	Gate     RTBDecisionGate       `json:"gate"`
}

func (b FrozenRTBBundle) validate() error {
	if b.Version != FrozenRTBBundleVersion ||
		b.Artifact.Training.Rows > MaxFrozenRTBSourceRows ||
		b.Artifact.Calibration.Rows > MaxFrozenRTBSourceRows {
		return fmt.Errorf("invalid frozen RTB bundle contract")
	}
	if err := b.Gate.validate(b.Artifact); err != nil {
		return err
	}
	seen := map[string]bool{b.Artifact.Training.SHA256: true, b.Artifact.Calibration.SHA256: true}
	for _, source := range b.Gate.SelectionSources {
		if source.Rows > MaxFrozenRTBSourceRows || seen[source.SHA256] {
			return fmt.Errorf("invalid frozen RTB selection source")
		}
		seen[source.SHA256] = true
	}
	for _, scenario := range b.Gate.Selection {
		for _, task := range []GateTaskMetrics{scenario.Identity, scenario.Platt, scenario.Isotonic} {
			for _, metric := range gateTasks(task) {
				if !validFrozenMetric(metric) {
					return fmt.Errorf("invalid frozen RTB selection metric")
				}
			}
		}
	}
	return nil
}

// validFrozenMetric checks the numeric domain and calibration-bin coverage
// of the existing metric contract. It is not a proof of dataset authenticity.
func validFrozenMetric(m Metrics) bool {
	inRange := func(v, lo, hi float64) bool {
		return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
	}
	const tolerance = 1e-12
	if m.N < 1 || !inRange(m.AUC, 0, 1) ||
		!inRange(m.LogLoss, 0, 35) || !inRange(m.Brier, 0, 1+tolerance) ||
		!inRange(m.Calibration.ECE, 0, 1+tolerance) ||
		m.Calibration.BinCount != 10 || len(m.Calibration.Bins) == 0 ||
		len(m.Calibration.Bins) > m.Calibration.BinCount {
		return false
	}
	total, previous := 0, -1
	ece := 0.0
	for _, bin := range m.Calibration.Bins {
		if bin.Index <= previous || bin.Index >= m.Calibration.BinCount ||
			bin.N <= 0 || bin.N > m.N-total ||
			!inRange(bin.MeanPrediction, 0, 1+tolerance) ||
			!inRange(bin.ObservedRate, 0, 1) {
			return false
		}
		lo := float64(bin.Index) / float64(m.Calibration.BinCount)
		hi := float64(bin.Index+1) / float64(m.Calibration.BinCount)
		if !inRange(bin.MeanPrediction, lo-tolerance, hi+tolerance) {
			return false
		}
		total += bin.N
		previous = bin.Index
		ece += float64(bin.N) / float64(m.N) * math.Abs(bin.MeanPrediction-bin.ObservedRate)
	}
	return total == m.N && math.Abs(ece-m.Calibration.ECE) <= tolerance
}

// FitFrozenRTBBundle only fits and selects on disjoint synthetic seeds.
// No evaluation seed, market experiment, or final holdout enters this API.
func FitFrozenRTBBundle(cfg simulator.Config, calibrationSeed uint64, selection []uint64) (FrozenRTBBundle, error) {
	if cfg.Requests < 1 || cfg.Requests > MaxFrozenRTBSourceRows ||
		cfg.Seed == calibrationSeed || len(selection) < 2 || len(selection) > 8 {
		return FrozenRTBBundle{}, fmt.Errorf("invalid frozen RTB fit configuration")
	}
	seeds := append([]uint64(nil), selection...)
	seen := map[uint64]bool{cfg.Seed: true, calibrationSeed: true}
	for _, seed := range seeds {
		if seen[seed] {
			return FrozenRTBBundle{}, fmt.Errorf("overlapping RTB selection seed")
		}
		seen[seed] = true
	}
	a, err := FitRTBCalibratedArtifact(cfg, calibrationSeed)
	if err != nil {
		return FrozenRTBBundle{}, err
	}
	g, err := fitDecisionGate(cfg, a, seeds)
	if err != nil {
		return FrozenRTBBundle{}, err
	}
	b := FrozenRTBBundle{Version: FrozenRTBBundleVersion, Artifact: a, Gate: g}
	if _, err := EncodeFrozenRTBBundle(b); err != nil {
		return FrozenRTBBundle{}, err
	}
	return b, nil
}

func EncodeFrozenRTBBundle(b FrozenRTBBundle) ([]byte, error) {
	if err := b.validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxFrozenRTBBundleBytes {
		return nil, fmt.Errorf("frozen RTB bundle exceeds size limit")
	}
	return raw, nil
}

func DecodeFrozenRTBBundle(raw []byte) (FrozenRTBBundle, error) {
	if len(raw) == 0 || len(raw) > MaxFrozenRTBBundleBytes {
		return FrozenRTBBundle{}, fmt.Errorf("invalid frozen RTB bundle size")
	}
	var b FrozenRTBBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return FrozenRTBBundle{}, err
	}
	canonical, err := EncodeFrozenRTBBundle(b)
	if err != nil {
		return FrozenRTBBundle{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return FrozenRTBBundle{}, err
	}
	if !bytes.Equal(compact.Bytes(), canonical) {
		return FrozenRTBBundle{}, fmt.Errorf("noncanonical frozen RTB bundle")
	}
	return b, nil
}

// FrozenRTBScores distinguishes selected probabilities from the raw response
// model; identity selection is not represented as Platt calibration.
type FrozenRTBScores struct {
	Method            CalibrationMethod `json:"method"`
	ModelSHA256       string            `json:"model_sha256"`
	CalibrationSHA256 string            `json:"calibration_sha256"`
	GateSHA256        string            `json:"gate_sha256"`
	RawCTR            float64           `json:"raw_pctr"`
	RawCVR            float64           `json:"raw_pcvr_given_click"`
	CTR               float64           `json:"pctr"`
	CVR               float64           `json:"pcvr_given_click"`
	Joint             float64           `json:"pconversion_given_impression"`
	CTRBPS            int64             `json:"ctr_bps"`
	CVRBPS            int64             `json:"conditional_cvr_bps"`
}

// FrozenRTBScorer contains only validated immutable model parameters and
// private copies of the selected calibration maps. Safe for concurrent
// scoring after construction; the zero value is deliberately unusable.
type FrozenRTBScorer struct {
	ready                    bool
	fit                      RTBFit
	ctrMap, cvrMap           Isotonic
	method                   CalibrationMethod
	model, calibration, gate string
}

func NewFrozenRTBScorer(b FrozenRTBBundle) (FrozenRTBScorer, error) {
	if _, err := EncodeFrozenRTBBundle(b); err != nil {
		return FrozenRTBScorer{}, err
	}
	return FrozenRTBScorer{
		ready: true, fit: artifactRTBFit(b.Artifact),
		ctrMap: append(Isotonic(nil), b.Gate.IsotonicCTR...),
		cvrMap: append(Isotonic(nil), b.Gate.IsotonicCVR...),
		method: b.Gate.Selected, model: b.Artifact.ModelSHA256,
		calibration: b.Artifact.CalibrationSHA256, gate: b.Gate.SHA256,
	}, nil
}

func (s FrozenRTBScorer) Score(f simulator.PrebidFeatures) (FrozenRTBScores, error) {
	if !s.ready {
		return FrozenRTBScores{}, fmt.Errorf("uninitialized frozen RTB scorer")
	}
	x, err := rtbFeatures(simulator.DatasetRow{Context: &f.Context, FloorMicroCPM: f.FloorMicroCPM})
	if err != nil {
		return FrozenRTBScores{}, err
	}
	p := gateProbability(s.method, s.fit.CTR, s.ctrMap, x)
	q := gateProbability(s.method, s.fit.CVR, s.cvrMap, x)
	return FrozenRTBScores{
		Method: s.method, ModelSHA256: s.model, CalibrationSHA256: s.calibration, GateSHA256: s.gate,
		RawCTR: probability(s.fit.CTR.Model.Weights, x), RawCVR: probability(s.fit.CVR.Model.Weights, x),
		CTR: p, CVR: q, Joint: p * q,
		CTRBPS: int64(math.Floor(p * 10000)), CVRBPS: int64(math.Floor(q * 10000)),
	}, nil
}
