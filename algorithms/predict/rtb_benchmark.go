package predict

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const RTBBenchmarkVersion = "rtb-frozen-holdouts/v1"

// RTBFitTask carries the frozen LR model and validation-only calibration.
// The enclosing report's feature schema determines the weight encoding.
type RTBFitTask struct {
	Model        Model `json:"model"`
	Calibration  Platt `json:"calibration"`
	TrainN       int   `json:"train_n"`
	CalibrationN int   `json:"calibration_n"`
}

type RTBFit struct {
	CTR RTBFitTask `json:"ctr"`
	CVR RTBFitTask `json:"conditional_cvr"`
}

type RTBMetricComparison struct {
	Raw        Metrics `json:"raw"`
	Calibrated Metrics `json:"calibrated"`
	Constant   Metrics `json:"constant"`
}

type RTBHoldout struct {
	Seed            uint64                   `json:"seed"`
	SourceSHA256    string                   `json:"source_sha256"`
	ScenarioSHA256  string                   `json:"scenario_sha256"`
	Splits          []simulator.DatasetSplit `json:"splits"`
	CTR             RTBMetricComparison      `json:"ctr"`
	CVR             RTBMetricComparison      `json:"conditional_cvr"`
	JointConversion RTBMetricComparison      `json:"joint_conversion"`
}

type RTBComparisonAggregate struct {
	Raw        MetricsAggregate `json:"raw"`
	Calibrated MetricsAggregate `json:"calibrated"`
	Constant   MetricsAggregate `json:"constant"`
}

type RTBBenchmarkAggregate struct {
	HoldoutCount    int                    `json:"holdout_count"`
	CTR             RTBComparisonAggregate `json:"ctr"`
	CVR             RTBComparisonAggregate `json:"conditional_cvr"`
	JointConversion RTBComparisonAggregate `json:"joint_conversion"`
}

// RTBBenchmarkReport is synthetic observed-policy evidence, not a serving
// artifact or evidence about counterfactual performance. The source's test
// partition is replay-verified but unused for fitting or holdout metrics.
type RTBBenchmarkReport struct {
	Version            string                   `json:"version"`
	ModelVersion       string                   `json:"model_version"`
	CalibrationVersion string                   `json:"calibration_version"`
	FeatureSchema      string                   `json:"feature_schema"`
	DatasetVersion     string                   `json:"dataset_version"`
	SourceVersion      string                   `json:"source_version"`
	SourceSHA256       string                   `json:"source_sha256"`
	ScenarioSHA256     string                   `json:"scenario_sha256"`
	Config             simulator.Config         `json:"config"`
	Strategy           simulator.Strategy       `json:"strategy"`
	Splits             []simulator.DatasetSplit `json:"splits"`
	Fit                RTBFit                   `json:"fit"`
	Holdouts           []RTBHoldout             `json:"holdouts"`
	Aggregate          RTBBenchmarkAggregate    `json:"aggregate"`
}

func fitRTBModels(rows []simulator.DatasetRow) (RTBFit, error) {
	var train, validation []simulator.DatasetRow
	for _, r := range rows {
		switch r.Split {
		case "train":
			train = append(train, r)
		case "validation":
			validation = append(validation, r)
		case "test":
			// Neither fitting nor calibration consumes the test split.
		default:
			return RTBFit{}, fmt.Errorf("unknown RTB split")
		}
	}
	tCTR, tCVR, _, err := rtbExamples(train)
	if err != nil {
		return RTBFit{}, fmt.Errorf("train: %w", err)
	}
	vCTR, vCVR, _, err := rtbExamples(validation)
	if err != nil {
		return RTBFit{}, fmt.Errorf("validation: %w", err)
	}
	return fitRTBExamples(tCTR, tCVR, vCTR, vCVR)
}

// fitRTBExamples is shared by the observed-policy benchmark and the
// separately seeded calibrated decision artifact. Callers choose slices;
// neither the test nor evaluation split is accepted by this fitter.
func fitRTBExamples(tCTR, tCVR, vCTR, vCVR []example) (RTBFit, error) {
	var fit RTBFit
	for _, task := range []struct {
		name              string
		train, validation []example
		dst               *RTBFitTask
	}{{"CTR", tCTR, vCTR, &fit.CTR}, {"conditional CVR", tCVR, vCVR, &fit.CVR}} {
		m, err := fitExamples(task.train)
		if err != nil {
			return RTBFit{}, fmt.Errorf("train %s: %w", task.name, err)
		}
		p, y := examplePredictions(m, task.validation)
		cal, err := fitPlatt(p, y)
		if err != nil {
			return RTBFit{}, fmt.Errorf("calibrate %s: %w", task.name, err)
		}
		if !validPlatt(cal) {
			return RTBFit{}, fmt.Errorf("invalid %s calibration", task.name)
		}
		*task.dst = RTBFitTask{Model: m, Calibration: cal, TrainN: len(task.train), CalibrationN: len(task.validation)}
	}
	return fit, nil
}

func compareRTBProbabilities(raw, calibrated []float64, constant float64, y []bool) (RTBMetricComparison, error) {
	var out RTBMetricComparison
	var err error
	if out.Raw, err = metrics(raw, y); err != nil {
		return RTBMetricComparison{}, err
	}
	if out.Calibrated, err = metrics(calibrated, y); err != nil {
		return RTBMetricComparison{}, err
	}
	p := make([]float64, len(y))
	for i := range p {
		p[i] = constant
	}
	if out.Constant, err = metrics(p, y); err != nil {
		return RTBMetricComparison{}, err
	}
	return out, nil
}

func evaluateRTBTask(fit RTBFitTask, es []example) (RTBMetricComparison, error) {
	p, y := examplePredictions(fit.Model, es)
	q := make([]float64, len(p))
	for i, v := range p {
		q[i] = fit.Calibration.apply(v)
	}
	return compareRTBProbabilities(p, q, fit.Model.Constant, y)
}

func evaluateRTBJoint(fit RTBFit, es []example) (RTBMetricComparison, error) {
	p, q, y := make([]float64, len(es)), make([]float64, len(es)), make([]bool, len(es))
	for i, e := range es {
		ctr, cvr := probability(fit.CTR.Model.Weights, e.x), probability(fit.CVR.Model.Weights, e.x)
		p[i] = ctr * cvr
		q[i] = fit.CTR.Calibration.apply(ctr) * fit.CVR.Calibration.apply(cvr)
		y[i] = e.y
	}
	return compareRTBProbabilities(p, q, fit.CTR.Model.Constant*fit.CVR.Model.Constant, y)
}

func evaluateRTBHoldout(ds simulator.Dataset, fit RTBFit) (RTBHoldout, error) {
	ctr, cvr, joint, err := rtbExamples(ds.Rows)
	if err != nil {
		return RTBHoldout{}, err
	}
	out := RTBHoldout{Seed: ds.Config.Seed, SourceSHA256: ds.SourceSHA256, ScenarioSHA256: ds.ScenarioSHA256, Splits: ds.Splits}
	if out.CTR, err = evaluateRTBTask(fit.CTR, ctr); err != nil {
		return RTBHoldout{}, fmt.Errorf("CTR: %w", err)
	}
	if out.CVR, err = evaluateRTBTask(fit.CVR, cvr); err != nil {
		return RTBHoldout{}, fmt.Errorf("conditional CVR: %w", err)
	}
	if out.JointConversion, err = evaluateRTBJoint(fit, joint); err != nil {
		return RTBHoldout{}, fmt.Errorf("joint conversion: %w", err)
	}
	return out, nil
}

func aggregateRTBTask(holds []RTBHoldout, selectTask func(RTBHoldout) RTBMetricComparison) RTBComparisonAggregate {
	raw, calibrated, constant := make([]Metrics, len(holds)), make([]Metrics, len(holds)), make([]Metrics, len(holds))
	for i, h := range holds {
		t := selectTask(h)
		raw[i], calibrated[i], constant[i] = t.Raw, t.Calibrated, t.Constant
	}
	return RTBComparisonAggregate{Raw: summarizeMetrics(raw), Calibrated: summarizeMetrics(calibrated), Constant: summarizeMetrics(constant)}
}

// BenchmarkRTB verifies one source, fits once on its train and validation
// observations, and evaluates all observed impressions/clicks from each
// independent seed under the same configuration and behavior strategy.
// Holdouts are neither pooled with fitting data nor used to select settings.
func BenchmarkRTB(source simulator.Report, strategy simulator.Strategy, seeds []uint64) (RTBBenchmarkReport, error) {
	if source.Version != simulator.ContextVersion {
		return RTBBenchmarkReport{}, fmt.Errorf("RTB benchmark requires %s", simulator.ContextVersion)
	}
	if len(seeds) < 2 || len(seeds) > 8 {
		return RTBBenchmarkReport{}, fmt.Errorf("require 2 to 8 holdout seeds")
	}
	seen := map[uint64]bool{source.Config.Seed: true}
	for _, seed := range seeds {
		if seen[seed] {
			return RTBBenchmarkReport{}, fmt.Errorf("duplicate or fitting seed in holdouts")
		}
		seen[seed] = true
	}
	ds, err := simulator.BuildDatasetFromReport(source, strategy)
	if err != nil {
		return RTBBenchmarkReport{}, err
	}
	fit, err := fitRTBModels(ds.Rows)
	if err != nil {
		return RTBBenchmarkReport{}, err
	}
	out := RTBBenchmarkReport{Version: RTBBenchmarkVersion, ModelVersion: RTBVersion, CalibrationVersion: CalibrationVersion, FeatureSchema: RTBFeatureSchema,
		DatasetVersion: ds.Version, SourceVersion: ds.SourceVersion, SourceSHA256: ds.SourceSHA256, ScenarioSHA256: ds.ScenarioSHA256, Config: ds.Config, Strategy: ds.Strategy, Splits: ds.Splits, Fit: fit}
	for _, seed := range seeds {
		cfg := ds.Config
		cfg.Seed = seed
		hold, err := simulator.BuildDataset(cfg, strategy)
		if err != nil {
			return RTBBenchmarkReport{}, fmt.Errorf("holdout seed %d: %w", seed, err)
		}
		item, err := evaluateRTBHoldout(hold, fit)
		if err != nil {
			return RTBBenchmarkReport{}, fmt.Errorf("holdout seed %d: %w", seed, err)
		}
		out.Holdouts = append(out.Holdouts, item)
	}
	out.Aggregate = RTBBenchmarkAggregate{HoldoutCount: len(out.Holdouts),
		CTR:             aggregateRTBTask(out.Holdouts, func(h RTBHoldout) RTBMetricComparison { return h.CTR }),
		CVR:             aggregateRTBTask(out.Holdouts, func(h RTBHoldout) RTBMetricComparison { return h.CVR }),
		JointConversion: aggregateRTBTask(out.Holdouts, func(h RTBHoldout) RTBMetricComparison { return h.JointConversion })}
	return out, nil
}
