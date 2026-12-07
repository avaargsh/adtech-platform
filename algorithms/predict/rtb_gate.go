package predict

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const RTBCalibrationGateVersion = "rtb-calibration-gate/v1"

type CalibrationMethod string

const (
	CalibrationIdentity CalibrationMethod = "identity"
	CalibrationPlatt    CalibrationMethod = "platt"
	CalibrationIsotonic CalibrationMethod = "isotonic"
)

type GateTaskMetrics struct {
	CTR             Metrics `json:"ctr"`
	CVR             Metrics `json:"conditional_cvr"`
	JointConversion Metrics `json:"joint_conversion"`
}

type GateScenario struct {
	Seed           uint64                   `json:"seed"`
	SourceSHA256   string                   `json:"source_sha256"`
	ScenarioSHA256 string                   `json:"scenario_sha256"`
	Splits         []simulator.DatasetSplit `json:"splits"`
}

type GateSelectionScenario struct {
	GateScenario
	Identity GateTaskMetrics `json:"identity"`
	Platt    GateTaskMetrics `json:"platt"`
	Isotonic GateTaskMetrics `json:"isotonic"`
}

// GateViolation makes every failed non-regression check auditable.
type GateViolation struct {
	Seed      uint64  `json:"seed"`
	Task      string  `json:"task"`
	Metric    string  `json:"metric"`
	Identity  float64 `json:"identity"`
	Candidate float64 `json:"candidate"`
}

type GateAssessment struct {
	Method          CalibrationMethod `json:"method"`
	Eligible        bool              `json:"eligible"`
	MeanLogLossGain float64           `json:"mean_log_loss_gain"`
	Reason          string            `json:"reason"`
	Violations      []GateViolation   `json:"violations"`
}

type GateEvaluationScenario struct {
	GateScenario
	Identity GateTaskMetrics `json:"identity"`
	Selected GateTaskMetrics `json:"selected"`
}

type GateMetricsAggregate struct {
	CTR             MetricsAggregate `json:"ctr"`
	CVR             MetricsAggregate `json:"conditional_cvr"`
	JointConversion MetricsAggregate `json:"joint_conversion"`
}

type GateEvaluationAggregate struct {
	Identity GateMetricsAggregate `json:"identity"`
	Selected GateMetricsAggregate `json:"selected"`
}

// Report is offline evidence only. A calibration choice covers the CTR/CVR
// pair together: joint conversion must not regress on any selection seed.
type RTBCalibrationGateReport struct {
	ModelVersion       string                   `json:"model_version"`
	CalibrationVersion string                   `json:"calibration_version"`
	SourceVersion      string                   `json:"source_version"`
	Assessments        []GateAssessment         `json:"assessments"`
	Version            string                   `json:"version"`
	FeatureSchema      string                   `json:"feature_schema"`
	DatasetVersion     string                   `json:"dataset_version"`
	SourceSHA256       string                   `json:"source_sha256"`
	ScenarioSHA256     string                   `json:"scenario_sha256"`
	Config             simulator.Config         `json:"config"`
	Strategy           simulator.Strategy       `json:"strategy"`
	Splits             []simulator.DatasetSplit `json:"splits"`
	Fit                RTBFit                   `json:"fit"`
	IsotonicCTR        Isotonic                 `json:"isotonic_ctr"`
	IsotonicCVR        Isotonic                 `json:"isotonic_cvr"`
	Selection          []GateSelectionScenario  `json:"selection"`
	Selected           CalibrationMethod        `json:"selected"`
	Evaluation         []GateEvaluationScenario `json:"evaluation"`
	Aggregate          GateEvaluationAggregate  `json:"aggregate"`
}

func fitRTBIsotonic(rows []simulator.DatasetRow, fit RTBFit) (Isotonic, Isotonic, error) {
	var validation []simulator.DatasetRow
	for _, r := range rows {
		if r.Split == "validation" {
			validation = append(validation, r)
		}
	}
	ctr, cvr, _, err := rtbExamples(validation)
	if err != nil {
		return nil, nil, err
	}
	p, y := examplePredictions(fit.CTR.Model, ctr)
	a, err := fitIsotonic(p, y)
	if err != nil {
		return nil, nil, fmt.Errorf("CTR: %w", err)
	}
	p, y = examplePredictions(fit.CVR.Model, cvr)
	b, err := fitIsotonic(p, y)
	if err != nil {
		return nil, nil, fmt.Errorf("CVR: %w", err)
	}
	return a, b, nil
}

func gateProbability(method CalibrationMethod, task RTBFitTask, iso Isotonic, x [5]float64) float64 {
	p := probability(task.Model.Weights, x)
	switch method {
	case CalibrationPlatt:
		return task.Calibration.apply(p)
	case CalibrationIsotonic:
		return iso.apply(p)
	default:
		return p
	}
}

func gateMetrics(fit RTBFit, a, b Isotonic, method CalibrationMethod, ctr, cvr, joint []example) (GateTaskMetrics, error) {
	var result GateTaskMetrics
	for _, task := range []struct {
		name   string
		data   []example
		score  func([5]float64) float64
		result *Metrics
	}{
		{"CTR", ctr, func(x [5]float64) float64 { return gateProbability(method, fit.CTR, a, x) }, &result.CTR},
		{"CVR", cvr, func(x [5]float64) float64 { return gateProbability(method, fit.CVR, b, x) }, &result.CVR},
		{"joint conversion", joint, func(x [5]float64) float64 {
			return gateProbability(method, fit.CTR, a, x) * gateProbability(method, fit.CVR, b, x)
		}, &result.JointConversion},
	} {
		p, y := make([]float64, len(task.data)), make([]bool, len(task.data))
		for i, e := range task.data {
			p[i], y[i] = task.score(e.x), e.y
		}
		m, err := metrics(p, y)
		if err != nil {
			return GateTaskMetrics{}, fmt.Errorf("%s: %w", task.name, err)
		}
		*task.result = m
	}
	return result, nil
}

func gateTasks(m GateTaskMetrics) [3]Metrics { return [3]Metrics{m.CTR, m.CVR, m.JointConversion} }

// selectCalibration requires no regression in LogLoss, Brier or ECE for
// every task on every selection seed, and strictly better mean LogLoss summed
// across tasks. Of eligible pairs, minimize that sum; ties prefer Platt.
// Identity is the default, not a candidate that needs to pass a gate.
func selectCalibration(selection []GateSelectionScenario) (CalibrationMethod, []GateAssessment) {
	if len(selection) == 0 {
		return CalibrationIdentity, nil
	}
	best := CalibrationIdentity
	bestLoss := 0.0
	var assessments []GateAssessment
	for _, method := range []CalibrationMethod{CalibrationPlatt, CalibrationIsotonic} {
		result := GateAssessment{Method: method, Violations: []GateViolation{}}
		var improvements []float64
		for _, s := range selection {
			candidate := s.Platt
			if method == CalibrationIsotonic {
				candidate = s.Isotonic
			}
			base := gateTasks(s.Identity)
			for i, m := range gateTasks(candidate) {
				r := base[i]
				for _, v := range []struct {
					name                string
					identity, candidate float64
				}{{"log_loss", r.LogLoss, m.LogLoss}, {"brier", r.Brier, m.Brier}, {"ece", r.Calibration.ECE, m.Calibration.ECE}} {
					if v.candidate > v.identity {
						result.Violations = append(result.Violations, GateViolation{Seed: s.Seed, Task: []string{"ctr", "conditional_cvr", "joint_conversion"}[i], Metric: v.name, Identity: v.identity, Candidate: v.candidate})
					}
				}
				improvements = append(improvements, r.LogLoss-m.LogLoss)
			}
		}
		result.MeanLogLossGain = summarize(improvements).Mean // sorted mean: seed order cannot affect selection
		switch {
		case len(result.Violations) > 0:
			result.Reason = "selection_metric_regression"
		case result.MeanLogLossGain <= 0:
			result.Reason = "no_strict_log_loss_gain"
		default:
			result.Eligible = true
			result.Reason = "eligible"
		}
		if result.Eligible && result.MeanLogLossGain > bestLoss {
			best, bestLoss = method, result.MeanLogLossGain
		}
		assessments = append(assessments, result)
	}
	return best, assessments
}

func gateSeeds(source uint64, selection, evaluation []uint64) error {
	seen := map[uint64]bool{source: true}
	for _, phase := range [][]uint64{selection, evaluation} {
		if len(phase) < 2 || len(phase) > 8 {
			return fmt.Errorf("require 2 to 8 seeds in each selection and evaluation phase")
		}
		for _, seed := range phase {
			if seen[seed] {
				return fmt.Errorf("duplicate or overlapping fitting/selection/evaluation seed %d", seed)
			}
			seen[seed] = true
		}
	}
	return nil
}

func gateScenario(ds simulator.Dataset) GateScenario {
	return GateScenario{Seed: ds.Config.Seed, SourceSHA256: ds.SourceSHA256, ScenarioSHA256: ds.ScenarioSHA256, Splits: ds.Splits}
}

func gateAggregate(rows []GateEvaluationScenario, selectMetrics func(GateEvaluationScenario) GateTaskMetrics) GateMetricsAggregate {
	ctr, cvr, joint := make([]Metrics, len(rows)), make([]Metrics, len(rows)), make([]Metrics, len(rows))
	for i, row := range rows {
		m := selectMetrics(row)
		ctr[i], cvr[i], joint[i] = m.CTR, m.CVR, m.JointConversion
	}
	return GateMetricsAggregate{CTR: summarizeMetrics(ctr), CVR: summarizeMetrics(cvr), JointConversion: summarizeMetrics(joint)}
}

// RunRTBCalibrationGate fits candidates on the replay-verified source train
// and validation only; selection and evaluation use disjoint independent
// seeds. Evaluation runs after selection and does not compare alternatives
// or change the selected method. One-class observations fail the whole report.
func RunRTBCalibrationGate(source simulator.Report, strategy simulator.Strategy, selection, evaluation []uint64) (RTBCalibrationGateReport, error) {
	if source.Version != simulator.ContextVersion {
		return RTBCalibrationGateReport{}, fmt.Errorf("RTB calibration gate requires %s", simulator.ContextVersion)
	}
	if err := gateSeeds(source.Config.Seed, selection, evaluation); err != nil {
		return RTBCalibrationGateReport{}, err
	}
	ds, err := simulator.BuildDatasetFromReport(source, strategy)
	if err != nil {
		return RTBCalibrationGateReport{}, err
	}
	fit, err := fitRTBModels(ds.Rows)
	if err != nil {
		return RTBCalibrationGateReport{}, err
	}
	a, b, err := fitRTBIsotonic(ds.Rows, fit)
	if err != nil {
		return RTBCalibrationGateReport{}, err
	}
	out := RTBCalibrationGateReport{Version: RTBCalibrationGateVersion, ModelVersion: RTBVersion, CalibrationVersion: CalibrationVersion, SourceVersion: ds.SourceVersion, FeatureSchema: RTBFeatureSchema, DatasetVersion: ds.Version, SourceSHA256: ds.SourceSHA256, ScenarioSHA256: ds.ScenarioSHA256, Config: ds.Config, Strategy: strategy, Splits: ds.Splits, Fit: fit, IsotonicCTR: a, IsotonicCVR: b}
	for _, seed := range selection {
		cfg := ds.Config
		cfg.Seed = seed
		hold, err := simulator.BuildDataset(cfg, strategy)
		if err != nil {
			return RTBCalibrationGateReport{}, fmt.Errorf("selection seed %d: %w", seed, err)
		}
		ctr, cvr, joint, err := rtbExamples(hold.Rows)
		if err != nil {
			return RTBCalibrationGateReport{}, fmt.Errorf("selection seed %d: %w", seed, err)
		}
		s := GateSelectionScenario{GateScenario: gateScenario(hold)}
		for _, candidate := range []struct {
			method CalibrationMethod
			dst    *GateTaskMetrics
		}{{CalibrationIdentity, &s.Identity}, {CalibrationPlatt, &s.Platt}, {CalibrationIsotonic, &s.Isotonic}} {
			*candidate.dst, err = gateMetrics(fit, a, b, candidate.method, ctr, cvr, joint)
			if err != nil {
				return RTBCalibrationGateReport{}, fmt.Errorf("selection seed %d %s: %w", seed, candidate.method, err)
			}
		}
		out.Selection = append(out.Selection, s)
	}
	out.Selected, out.Assessments = selectCalibration(out.Selection)
	for _, seed := range evaluation {
		cfg := ds.Config
		cfg.Seed = seed
		hold, err := simulator.BuildDataset(cfg, strategy)
		if err != nil {
			return RTBCalibrationGateReport{}, fmt.Errorf("evaluation seed %d: %w", seed, err)
		}
		ctr, cvr, joint, err := rtbExamples(hold.Rows)
		if err != nil {
			return RTBCalibrationGateReport{}, fmt.Errorf("evaluation seed %d: %w", seed, err)
		}
		e := GateEvaluationScenario{GateScenario: gateScenario(hold)}
		e.Identity, err = gateMetrics(fit, a, b, CalibrationIdentity, ctr, cvr, joint)
		if err != nil {
			return RTBCalibrationGateReport{}, fmt.Errorf("evaluation seed %d: %w", seed, err)
		}
		e.Selected = e.Identity
		if out.Selected != CalibrationIdentity {
			e.Selected, err = gateMetrics(fit, a, b, out.Selected, ctr, cvr, joint)
			if err != nil {
				return RTBCalibrationGateReport{}, fmt.Errorf("evaluation seed %d: %w", seed, err)
			}
		}
		out.Evaluation = append(out.Evaluation, e)
	}
	out.Aggregate = GateEvaluationAggregate{Identity: gateAggregate(out.Evaluation, func(e GateEvaluationScenario) GateTaskMetrics { return e.Identity }), Selected: gateAggregate(out.Evaluation, func(e GateEvaluationScenario) GateTaskMetrics { return e.Selected })}
	return out, nil
}
