package predict

import "github.com/avaargsh/adtech-platform/algorithms/contextdata"

// evaluateJoint measures conversion per observed impression, not per click.
// The constant comparator is the product of the two train-only prevalences,
// which is the training impression-level conversion rate.
func evaluateJoint(ctr, cvr Model, s contextdata.Split) (Evaluation, error) {
	es := make([]example, 0, len(s.Rows))
	for _, row := range s.Rows {
		x, err := features(row)
		if err != nil {
			return Evaluation{}, err
		}
		es = append(es, example{x, row.Conversion})
	}
	return evaluateJointExamples(ctr, cvr, s.Name, es)
}

func evaluateJointExamples(ctr, cvr Model, split string, es []example) (Evaluation, error) {
	p, q, y := make([]float64, len(es)), make([]float64, len(es)), make([]bool, len(es))
	for i, e := range es {
		p[i] = probability(ctr.Weights, e.x) * probability(cvr.Weights, e.x)
		q[i] = ctr.Constant * cvr.Constant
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
