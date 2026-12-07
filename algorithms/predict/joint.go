package predict

import "github.com/avaargsh/adtech-platform/algorithms/contextdata"

// evaluateJoint measures conversion per observed impression, not per click.
// The constant comparator is the product of the two train-only prevalences,
// which is the training impression-level conversion rate.
func evaluateJoint(ctr, cvr Model, s contextdata.Split) (Evaluation, error) {
	p, q, y := make([]float64, len(s.Rows)), make([]float64, len(s.Rows)), make([]bool, len(s.Rows))
	for i, row := range s.Rows {
		x, err := features(row)
		if err != nil {
			return Evaluation{}, err
		}
		p[i] = probability(ctr.Weights, x) * probability(cvr.Weights, x)
		q[i] = ctr.Constant * cvr.Constant
		y[i] = row.Conversion
	}
	a, err := metrics(p, y)
	if err != nil {
		return Evaluation{}, err
	}
	b, err := metrics(q, y)
	if err != nil {
		return Evaluation{}, err
	}
	return Evaluation{Split: s.Name, Model: a, Constant: b}, nil
}
