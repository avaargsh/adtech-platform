package predict

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

// Exercise the public training entry point with two independently generated,
// structurally valid holdouts, rather than calling fit directly on fixed rows.
func TestPublicRunHoldoutIsolation(t *testing.T) {
	cfg := contextdata.DefaultConfig()
	original, err := contextdata.Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, err := Run(original)
	if err != nil {
		t.Fatal(err)
	}

	cfg.ValidationSeed += 1000
	cfg.TestSeed += 2000
	changed, err := contextdata.Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(original.Splits[0], changed.Splits[0]) {
		t.Fatal("training fixture changed")
	}
	for i := 1; i < 3; i++ {
		if reflect.DeepEqual(original.Splits[i].Rows, changed.Splits[i].Rows) {
			t.Fatalf("holdout %d did not change", i)
		}
	}
	second, err := Run(changed)
	if err != nil {
		t.Fatal(err)
	}
	if first.CTR.Model != second.CTR.Model || first.CVR.Model != second.CVR.Model {
		t.Fatal("holdout affected fitted model or training-only constant")
	}
	for i := 1; i < 3; i++ {
		ctr := second.CTR.Evaluations[i-1]
		cvr := second.CVR.Evaluations[i-1]
		split := changed.Splits[i]
		if ctr.Split != split.Name || cvr.Split != split.Name ||
			ctr.Model.N != len(split.Rows) || ctr.Constant.N != len(split.Rows) ||
			cvr.Model.N != split.Clicks || cvr.Constant.N != split.Clicks {
			t.Fatalf("incorrect evaluation population for %s", split.Name)
		}
	}
}
