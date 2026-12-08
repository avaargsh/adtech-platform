package predict

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

func TestJointConversionEvaluationUsesAllImpressions(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil { t.Fatal(err) }
	report, err := Run(ds)
	if err != nil { t.Fatal(err) }
	artifact, err := NewArtifact(report)
	if err != nil { t.Fatal(err) }
	if len(report.JointConversion) != 2 { t.Fatal("missing joint holdout evaluations") }
	for i, split := range ds.Splits[1:] {
		p, q := make([]float64, 0, len(split.Rows)), make([]float64, 0, len(split.Rows))
		y := make([]bool, 0, len(split.Rows))
		for _, row := range split.Rows {
			score, err := artifact.Score(Context{row.Device, row.Placement, row.Category})
			if err != nil { t.Fatal(err) }
			if score.Joint != score.CTR*score.CVR { t.Fatal("incorrect joint probability") }
			p = append(p, score.Joint)
			q = append(q, report.CTR.Model.Constant*report.CVR.Model.Constant)
			y = append(y, row.Conversion)
		}
		want, err := metrics(p, y)
		if err != nil { t.Fatal(err) }
		constant, err := metrics(q, y)
		if err != nil { t.Fatal(err) }
		got := report.JointConversion[i]
		if got.Split != split.Name || got.Model.N != len(split.Rows) ||
			!reflect.DeepEqual(got.Model, want) || !reflect.DeepEqual(got.Constant, constant) {
			t.Fatalf("joint evaluation does not reproduce artifact scores: %+v", got)
		}
		if got.Model.N == report.CVR.Evaluations[i].Model.N {
			t.Fatal("joint conversion incorrectly restricted to clicked impressions")
		}
	}
}
