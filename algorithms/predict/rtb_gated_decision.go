package predict

import (
	"fmt"
	"math"
	"reflect"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const RTBGatedDecisionVersion = "rtb-gated-decision/v1"

// RTBDecisionGate binds a calibration choice to the exact existing model
// artifact and its independent calibration rows. It is reproducible offline
// evidence, not an authenticated activation or serving artifact.
type RTBDecisionGate struct {
	Version           string                  `json:"version"`
	ModelSHA256       string                  `json:"model_sha256"`
	CalibrationSHA256 string                  `json:"calibration_sha256"`
	IsotonicCTR       Isotonic                `json:"isotonic_ctr"`
	IsotonicCVR       Isotonic                `json:"isotonic_cvr"`
	SelectionSources  []RTBDataSource         `json:"selection_sources"`
	Selection         []GateSelectionScenario `json:"selection"`
	Assessments       []GateAssessment        `json:"assessments"`
	Selected          CalibrationMethod       `json:"selected"`
	SHA256            string                  `json:"gate_sha256"`
}

type RTBGatedDecisionExperiment struct {
	Version  string                            `json:"version"`
	Artifact RTBCalibratedArtifact             `json:"artifact"`
	Gate     RTBDecisionGate                   `json:"gate"`
	Holdout  RTBDataSource                     `json:"response_holdout"`
	Response GateEvaluationScenario            `json:"response"`
	Market   simulator.MarketSurplusExperiment `json:"market"`
}

func artifactRTBFit(a RTBCalibratedArtifact) RTBFit {
	return RTBFit{
		CTR: RTBFitTask{Model: a.CTR, Calibration: a.CTRCalibration, TrainN: a.Training.CTRN, CalibrationN: a.Calibration.CTRN},
		CVR: RTBFitTask{Model: a.CVR, Calibration: a.CVRCalibration, TrainN: a.Training.CVRN, CalibrationN: a.Calibration.CVRN},
	}
}

func (g RTBDecisionGate) fingerprint() (string, error) {
	g.SHA256 = ""
	return digestJSON(g)
}

func validIsotonic(m Isotonic, count int) bool {
	if len(m) == 0 || len(m) > count {
		return false
	}
	total := 0
	lastUpper, lastProbability := -1.0, 0.0
	for _, b := range m {
		if math.IsNaN(b.Upper) || math.IsNaN(b.Probability) || b.Upper < 0 || b.Upper > 1 || b.Upper <= lastUpper ||
			b.Probability < isotonicEpsilon || b.Probability > 1-isotonicEpsilon || b.Probability < lastProbability ||
			b.N <= 0 || b.N > count-total {
			return false
		}
		total += b.N
		lastUpper, lastProbability = b.Upper, b.Probability
	}
	return total == count
}

func (g RTBDecisionGate) validate(a RTBCalibratedArtifact) error {
	if err := a.validate(); err != nil {
		return err
	}
	if g.Version != RTBCalibrationGateVersion || g.ModelSHA256 != a.ModelSHA256 || g.CalibrationSHA256 != a.CalibrationSHA256 ||
		!validIsotonic(g.IsotonicCTR, a.Calibration.CTRN) || !validIsotonic(g.IsotonicCVR, a.Calibration.CVRN) ||
		len(g.Selection) < 2 || len(g.Selection) > 8 || len(g.Selection) != len(g.SelectionSources) {
		return fmt.Errorf("invalid RTB decision gate binding")
	}
	seen := map[uint64]bool{a.Training.Seed: true, a.Calibration.Seed: true}
	for i, s := range g.SelectionSources {
		if !validRTBSource(s) || seen[s.Seed] || s.Seed != g.Selection[i].Seed || s.SHA256 == a.Training.SHA256 || s.SHA256 == a.Calibration.SHA256 {
			return fmt.Errorf("invalid gate selection provenance")
		}
		seen[s.Seed] = true
		for _, m := range []GateTaskMetrics{g.Selection[i].Identity, g.Selection[i].Platt, g.Selection[i].Isotonic} {
			if m.CTR.N != s.CTRN || m.CVR.N != s.CVRN || m.JointConversion.N != s.CTRN {
				return fmt.Errorf("gate selection metric coverage mismatch")
			}
		}
	}
	selected, assessments := selectCalibration(g.Selection)
	if selected != g.Selected || !reflect.DeepEqual(assessments, g.Assessments) {
		return fmt.Errorf("inconsistent RTB gate choice")
	}
	digest, err := g.fingerprint()
	if err != nil || digest != g.SHA256 {
		return fmt.Errorf("RTB gate fingerprint mismatch")
	}
	return nil
}

// The scorer validates the binding once, copies the selected maps, and
// exposes only typed prebid features to the frozen response model.
func (g RTBDecisionGate) scorer(a RTBCalibratedArtifact) (simulator.ResponseScorer, error) {
	if err := g.validate(a); err != nil {
		return nil, err
	}
	fit := artifactRTBFit(a)
	ctrMap, cvrMap := append(Isotonic(nil), g.IsotonicCTR...), append(Isotonic(nil), g.IsotonicCVR...)
	method := g.Selected
	return func(f simulator.PrebidFeatures) (int64, int64, error) {
		x, err := rtbFeatures(simulator.DatasetRow{Context: &f.Context, FloorMicroCPM: f.FloorMicroCPM})
		if err != nil {
			return 0, 0, err
		}
		p, q := gateProbability(method, fit.CTR, ctrMap, x), gateProbability(method, fit.CVR, cvrMap, x)
		return int64(math.Floor(p * 10000)), int64(math.Floor(q * 10000)), nil
	}, nil
}

func gatedDecisionSeeds(train, cal, evaluation uint64, selection []uint64) error {
	if train == cal || train == evaluation || cal == evaluation || len(selection) < 2 || len(selection) > 8 {
		return fmt.Errorf("require distinct train/calibration/evaluation seeds and 2 to 8 selection seeds")
	}
	seen := map[uint64]bool{train: true, cal: true, evaluation: true}
	for _, seed := range selection {
		if seen[seed] {
			return fmt.Errorf("overlapping RTB gate seed %d", seed)
		}
		seen[seed] = true
	}
	return nil
}

func fitDecisionGate(cfg simulator.Config, a RTBCalibratedArtifact, selection []uint64) (RTBDecisionGate, error) {
	fit := artifactRTBFit(a)
	calCfg := cfg
	calCfg.Seed = a.Calibration.Seed
	cal, err := simulator.BuildObservationDataset(calCfg)
	if err != nil {
		return RTBDecisionGate{}, err
	}
	ctr, cvr, _, err := rtbExamples(cal.Rows)
	if err != nil {
		return RTBDecisionGate{}, err
	}
	source, err := rtbDataSource(calCfg.Seed, cal.Rows, ctr, cvr)
	if err != nil || source != a.Calibration {
		return RTBDecisionGate{}, fmt.Errorf("calibration rows do not match artifact")
	}
	p, y := examplePredictions(fit.CTR.Model, ctr)
	isoCTR, err := fitIsotonic(p, y)
	if err != nil {
		return RTBDecisionGate{}, err
	}
	p, y = examplePredictions(fit.CVR.Model, cvr)
	isoCVR, err := fitIsotonic(p, y)
	if err != nil {
		return RTBDecisionGate{}, err
	}
	g := RTBDecisionGate{Version: RTBCalibrationGateVersion, ModelSHA256: a.ModelSHA256, CalibrationSHA256: a.CalibrationSHA256, IsotonicCTR: isoCTR, IsotonicCVR: isoCVR}
	for _, seed := range selection {
		c := cfg
		c.Seed = seed
		ds, err := simulator.BuildObservationDataset(c)
		if err != nil {
			return RTBDecisionGate{}, fmt.Errorf("selection seed %d: %w", seed, err)
		}
		ctr, cvr, joint, err := rtbExamples(ds.Rows)
		if err != nil {
			return RTBDecisionGate{}, err
		}
		s, err := rtbDataSource(seed, ds.Rows, ctr, cvr)
		if err != nil {
			return RTBDecisionGate{}, err
		}
		row := GateSelectionScenario{GateScenario: gateScenario(ds)}
		for _, m := range []struct {
			method CalibrationMethod
			dst    *GateTaskMetrics
		}{{CalibrationIdentity, &row.Identity}, {CalibrationPlatt, &row.Platt}, {CalibrationIsotonic, &row.Isotonic}} {
			*m.dst, err = gateMetrics(fit, isoCTR, isoCVR, m.method, ctr, cvr, joint)
			if err != nil {
				return RTBDecisionGate{}, fmt.Errorf("selection seed %d: %w", seed, err)
			}
		}
		g.SelectionSources = append(g.SelectionSources, s)
		g.Selection = append(g.Selection, row)
	}
	g.Selected, g.Assessments = selectCalibration(g.Selection)
	g.SHA256, err = g.fingerprint()
	if err != nil {
		return RTBDecisionGate{}, err
	}
	if err := g.validate(a); err != nil {
		return RTBDecisionGate{}, err
	}
	return g, nil
}

// RunRTBGatedDecisionExperiment selects calibration on independent fully
// observed synthetic scenarios using the actual decision artifact, not a
// different benchmark's model. Only the frozen selected pair reaches surplus
// bidding. The existing market validation seed remains the calibration seed;
// neither selection nor market fitting observes the final evaluation seed.
func RunRTBGatedDecisionExperiment(cfg simulator.Config, validationSeed uint64, selection []uint64, evaluationSeed uint64) (RTBGatedDecisionExperiment, error) {
	if err := gatedDecisionSeeds(cfg.Seed, validationSeed, evaluationSeed, selection); err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	a, err := FitRTBCalibratedArtifact(cfg, validationSeed)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	gate, err := fitDecisionGate(cfg, a, selection)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	score, err := gate.scorer(a)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	evalCfg := cfg
	evalCfg.Seed = evaluationSeed
	ds, err := simulator.BuildObservationDataset(evalCfg)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	ctr, cvr, joint, err := rtbExamples(ds.Rows)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	hold, err := rtbDataSource(evaluationSeed, ds.Rows, ctr, cvr)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	response := GateEvaluationScenario{GateScenario: gateScenario(ds)}
	fit := artifactRTBFit(a)
	response.Identity, err = gateMetrics(fit, gate.IsotonicCTR, gate.IsotonicCVR, CalibrationIdentity, ctr, cvr, joint)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	response.Selected = response.Identity
	if gate.Selected != CalibrationIdentity {
		response.Selected, err = gateMetrics(fit, gate.IsotonicCTR, gate.IsotonicCVR, gate.Selected, ctr, cvr, joint)
		if err != nil {
			return RTBGatedDecisionExperiment{}, err
		}
	}
	market, err := simulator.RunScoredMarketSurplusExperiment(cfg, validationSeed, evaluationSeed, score)
	if err != nil {
		return RTBGatedDecisionExperiment{}, err
	}
	return RTBGatedDecisionExperiment{Version: RTBGatedDecisionVersion, Artifact: a, Gate: gate, Holdout: hold, Response: response, Market: market}, nil
}
