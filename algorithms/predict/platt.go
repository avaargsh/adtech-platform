package predict

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

const CalibrationVersion = "ad-platt/v1"

type Platt struct {
	Intercept float64 `json:"intercept"`
	Slope     float64 `json:"slope"`
}

func logit(p float64) float64 {
	p = math.Max(1e-12, math.Min(1-1e-12, p))
	return math.Log(p / (1 - p))
}

func (c Platt) apply(p float64) float64 {
	return 1 / (1 + math.Exp(-(c.Intercept + c.Slope*logit(p))))
}

func fitPlatt(p []float64, y []bool) (Platt, error) {
	if _, err := metrics(p, y); err != nil {
		return Platt{}, err
	}
	c := Platt{Slope: 1}
	for step := 0; step < 1000; step++ {
		var a, b float64
		for i, v := range p {
			d := c.apply(v)
			if y[i] {
				d--
			}
			a += d
			b += d * logit(v)
		}
		c.Intercept -= 0.05 * a / float64(len(p))
		c.Slope = math.Max(0.001, c.Slope-0.05*b/float64(len(p)))
	}
	return c, nil
}

type CalibrationTask struct {
	Parameters   Platt   `json:"parameters"`
	CalibrationN int     `json:"calibration_n"`
	Raw          Metrics `json:"raw"`
	Calibrated   Metrics `json:"calibrated"`
}

type CalibrationReport struct {
	Version     string             `json:"version"`
	Config      contextdata.Config `json:"config"`
	ModelSHA256 string             `json:"model_sha256"`
	CTR         CalibrationTask    `json:"ctr"`
	CVR         CalibrationTask    `json:"conditional_cvr"`
}

// modelFingerprint binds the learned weights to the training data contract only.
// Validation and test seeds are intentionally excluded: they must not change
// the identity of a model trained on the same training split.
func modelFingerprint(version string, config contextdata.Config, ctr, cvr Model) (string, error) {
	training := struct {
		TrainSeed uint64 `json:"train_seed"`
		TrainRows int `json:"train_rows"`
	}{config.TrainSeed, config.TrainRows}
	payload := struct {
		Version string `json:"version"`
		FeatureSchema string `json:"feature_schema"`
		DatasetVersion string `json:"dataset_version"`
		Training struct {
			TrainSeed uint64 `json:"train_seed"`
			TrainRows int `json:"train_rows"`
		} `json:"training"`
		CTR Model `json:"ctr"`
		CVR Model `json:"cvr"`
	}{version, FeatureSchema, contextdata.Version, training, ctr, cvr}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode model fingerprint: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func examplePredictions(m Model, es []example) ([]float64, []bool) {
	p, y := make([]float64, len(es)), make([]bool, len(es))
	for i, e := range es {
		p[i], y[i] = probability(m.Weights, e.x), e.y
	}
	return p, y
}

func predictions(m Model, rows []contextdata.Row, cvr bool) ([]float64, []bool, error) {
	es, err := examples(rows, cvr)
	if err != nil {
		return nil, nil, err
	}
	p, y := examplePredictions(m, es)
	return p, y, nil
}

// Calibrate fits LR on train, Platt on validation, and reports only test metrics.
// Positive slope preserves ranking apart from floating-point saturation or ties.
// The supplied synthetic holdout must not be used to choose calibration settings.
func Calibrate(ds contextdata.Dataset) (CalibrationReport, error) {
	r, err := Run(ds)
	if err != nil {
		return CalibrationReport{}, err
	}
	fingerprint, err := modelFingerprint(r.Version, r.Config, r.CTR.Model, r.CVR.Model)
	if err != nil {
		return CalibrationReport{}, err
	}
	out := CalibrationReport{Version: CalibrationVersion, Config: ds.Config, ModelSHA256: fingerprint}
	for i, task := range []*CalibrationTask{&out.CTR, &out.CVR} {
		m := r.CTR.Model
		if i == 1 {
			m = r.CVR.Model
		}
		p, y, err := predictions(m, ds.Splits[1].Rows, i == 1)
		if err != nil {
			return CalibrationReport{}, err
		}
		task.Parameters, err = fitPlatt(p, y)
		if err != nil {
			return CalibrationReport{}, err
		}
		task.CalibrationN = len(p)
		p, y, err = predictions(m, ds.Splits[2].Rows, i == 1)
		if err != nil {
			return CalibrationReport{}, err
		}
		q := make([]float64, len(p))
		for j, v := range p {
			q[j] = task.Parameters.apply(v)
		}
		if task.Raw, err = metrics(p, y); err != nil {
			return CalibrationReport{}, err
		}
		if task.Calibrated, err = metrics(q, y); err != nil {
			return CalibrationReport{}, err
		}
	}
	return out, nil
}
