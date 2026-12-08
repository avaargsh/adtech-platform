package predict

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

// Re-evaluate both held-out splits using only a reloaded scoring artifact.
// In particular, conditional CVR metrics must exclude unclicked impressions.
func TestReloadedArtifactReproducesHoldoutEvaluation(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(ds)
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := NewArtifact(report)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeArtifact(artifact)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := DecodeArtifact(raw)
	if err != nil {
		t.Fatal(err)
	}

	for i, split := range ds.Splits[1:] {
		t.Run(split.Name, func(t *testing.T) {
			ctr, cvr := []float64{}, []float64{}
			clicks, conversions := []bool{}, []bool{}
			for _, row := range split.Rows {
				scores, err := loaded.Score(Context{row.Device, row.Placement, row.Category})
				if err != nil {
					t.Fatal(err)
				}
				ctr = append(ctr, scores.CTR)
				clicks = append(clicks, row.Click)
				if row.Click {
					cvr = append(cvr, scores.CVR)
					conversions = append(conversions, *row.ConversionGivenClick)
				}
			}
			for _, task := range []struct {
				name string
				p []float64
				y []bool
				want Evaluation
				n int
			}{
				{"ctr", ctr, clicks, report.CTR.Evaluations[i], len(split.Rows)},
				{"conditional_cvr", cvr, conversions, report.CVR.Evaluations[i], split.Clicks},
			} {
				got, err := metrics(task.p, task.y)
				if err != nil {
					t.Fatal(err)
				}
				if task.want.Split != split.Name || got.N != task.n || !reflect.DeepEqual(got, task.want.Model) {
					t.Fatalf("%s reloaded evaluation mismatch: got %+v, want %+v", task.name, got, task.want.Model)
				}
				total := 0
				for _, bin := range got.Calibration.Bins {
					total += bin.N
				}
				if total != task.n {
					t.Fatalf("%s calibration population %d, want %d", task.name, total, task.n)
				}
			}
		})
	}
}
