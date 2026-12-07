// Package predict evaluates deterministic CPU-only synthetic response baselines.
package predict

import (
	"fmt"
	"math"
	"sort"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

const Version = "ad-lr/v1"

// Weights follow the enclosing report or artifact feature schema.
// The original context fixture uses intercept, mobile, feed, electronics, grocery.
type Model struct {
	Weights  [5]float64 `json:"weights"`
	Constant float64    `json:"constant"`
}
type Metrics struct {
	N           int         `json:"n"`
	AUC         float64     `json:"auc"`
	LogLoss     float64     `json:"log_loss"`
	Brier       float64     `json:"brier"`
	Calibration Calibration `json:"calibration"`
}
type Evaluation struct {
	Split    string  `json:"split"`
	Model    Metrics `json:"model"`
	Constant Metrics `json:"constant"`
}
type TaskReport struct {
	Model       Model        `json:"model"`
	Evaluations []Evaluation `json:"evaluations"`
}
type Report struct {
	Version         string             `json:"version"`
	Config          contextdata.Config `json:"config"`
	CTR             TaskReport         `json:"ctr"`
	CVR             TaskReport         `json:"conditional_cvr"`
	JointConversion []Evaluation       `json:"joint_conversion"`
}

type example struct {
	x [5]float64
	y bool
}

func features(r contextdata.Row) ([5]float64, error) {
	x := [5]float64{1, 0, 0, 0, 0}
	switch r.Device {
	case "desktop":
	case "mobile":
		x[1] = 1
	default:
		return x, fmt.Errorf("unknown device")
	}
	switch r.Placement {
	case "banner":
	case "feed":
		x[2] = 1
	default:
		return x, fmt.Errorf("unknown placement")
	}
	switch r.Category {
	case "apparel":
	case "electronics":
		x[3] = 1
	case "grocery":
		x[4] = 1
	default:
		return x, fmt.Errorf("unknown category")
	}
	return x, nil
}
func examples(rows []contextdata.Row, cvr bool) ([]example, error) {
	out := make([]example, 0, len(rows))
	for _, r := range rows {
		x, err := features(r)
		if err != nil {
			return nil, err
		}
		if r.Click != (r.ConversionGivenClick != nil) || (!r.Click && r.Conversion) || (r.Click && *r.ConversionGivenClick != r.Conversion) {
			return nil, fmt.Errorf("invalid label chain")
		}
		if cvr && !r.Click {
			continue
		}
		y := r.Click
		if cvr {
			y = *r.ConversionGivenClick
		}
		out = append(out, example{x, y})
	}
	return out, nil
}
func probability(w, x [5]float64) float64 {
	z := 0.0
	for i := range w {
		z += w[i] * x[i]
	}
	return 1 / (1 + math.Exp(-z))
}
func fit(rows []contextdata.Row, cvr bool) (Model, error) {
	es, err := examples(rows, cvr)
	if err != nil {
		return Model{}, err
	}
	return fitExamples(es)
}

func fitExamples(es []example) (Model, error) {
	var n int
	for _, e := range es {
		if e.y {
			n++
		}
	}
	if n == 0 || n == len(es) {
		return Model{}, fmt.Errorf("training requires both classes")
	}
	m := Model{Constant: float64(n) / float64(len(es))}
	m.Weights[0] = math.Log(m.Constant / (1 - m.Constant))
	// Fixed full-batch gradient descent; no holdout selection or tuning.
	for step := 0; step < 1000; step++ {
		var g [5]float64
		for _, e := range es {
			d := probability(m.Weights, e.x)
			if e.y {
				d--
			}
			for j := range g {
				g[j] += d * e.x[j]
			}
		}
		for j := range g {
			m.Weights[j] -= 0.5 * g[j] / float64(len(es))
		}
	}
	return m, nil
}
func metrics(p []float64, y []bool) (Metrics, error) {
	if len(p) == 0 || len(p) != len(y) {
		return Metrics{}, fmt.Errorf("invalid metric inputs")
	}
	type pair struct {
		p float64
		y bool
	}
	ordered := make([]pair, len(p))
	m := Metrics{N: len(p)}
	pos := 0
	for i, v := range p {
		if math.IsNaN(v) || v < 0 || v > 1 {
			return Metrics{}, fmt.Errorf("invalid probability")
		}
		ordered[i] = pair{v, y[i]}
		target := 0.0
		if y[i] {
			target = 1
			pos++
		}
		d := v - target
		m.Brier += d * d
		v = math.Max(1e-15, math.Min(1-1e-15, v))
		m.LogLoss -= target*math.Log(v) + (1-target)*math.Log1p(-v)
	}
	if pos == 0 || pos == len(p) {
		return Metrics{}, fmt.Errorf("AUC requires both classes")
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].p < ordered[j].p })
	var lowerNeg int
	var wins float64
	for i := 0; i < len(ordered); {
		j := i
		gp, gn := 0, 0
		for j < len(ordered) && ordered[j].p == ordered[i].p {
			if ordered[j].y {
				gp++
			} else {
				gn++
			}
			j++
		}
		wins += float64(gp) * (float64(lowerNeg) + 0.5*float64(gn))
		lowerNeg += gn
		i = j
	}
	m.AUC = wins / (float64(pos) * float64(len(p)-pos))
	m.LogLoss /= float64(len(p))
	m.Brier /= float64(len(p))
	cal, err := calibration(p, y)
	if err != nil {
		return Metrics{}, err
	}
	m.Calibration = cal
	return m, nil
}
func evaluate(m Model, s contextdata.Split, cvr bool) (Evaluation, error) {
	es, err := examples(s.Rows, cvr)
	if err != nil {
		return Evaluation{}, err
	}
	return evaluateExamples(m, s.Name, es)
}

func evaluateExamples(m Model, split string, es []example) (Evaluation, error) {
	p, q, y := make([]float64, len(es)), make([]float64, len(es)), make([]bool, len(es))
	for i, e := range es {
		p[i] = probability(m.Weights, e.x)
		q[i] = m.Constant
		y[i] = e.y
	}
	a, err := metrics(p, y)
	if err != nil {
		return Evaluation{}, err
	}
	b, err := metrics(q, y)
	if err != nil {
		return Evaluation{}, err
	}
	return Evaluation{Split: split, Model: a, Constant: b}, nil
}

// Run fits only train and reports fixed validation and test metrics. It accepts
// only the synthetic context fixture, not auction-observed production data.
func Run(ds contextdata.Dataset) (Report, error) {
	if err := contextdata.Validate(ds); err != nil {
		return Report{}, fmt.Errorf("validate prediction dataset: %w", err)
	}
	out := Report{Version: Version, Config: ds.Config}
	for i, t := range []*TaskReport{&out.CTR, &out.CVR} {
		m, err := fit(ds.Splits[0].Rows, i == 1)
		if err != nil {
			return Report{}, err
		}
		t.Model = m
		for _, s := range ds.Splits[1:] {
			e, err := evaluate(m, s, i == 1)
			if err != nil {
				return Report{}, err
			}
			t.Evaluations = append(t.Evaluations, e)
		}
	}
	for _, s := range ds.Splits[1:] {
		e, err := evaluateJoint(out.CTR.Model, out.CVR.Model, s)
		if err != nil {
			return Report{}, err
		}
		out.JointConversion = append(out.JointConversion, e)
	}
	return out, nil
}
