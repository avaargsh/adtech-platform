package predict

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

func TestCalibrationHoldoutIsolation(t *testing.T) {
	cfg := contextdata.DefaultConfig()
	cfg.TestSeed = 2044
	ds, err := contextdata.Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Calibrate(ds)
	if err != nil {
		t.Fatal(err)
	}
	cfg.TestSeed++
	ds2, err := contextdata.Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Calibrate(ds2)
	if err != nil {
		t.Fatal(err)
	}
	if a.ModelSHA256 == "" || a.ModelSHA256 != b.ModelSHA256 {\n\t\tt.Fatal("training model fingerprint changed with holdout seed")\n\t}\n\tif a.CTR.Parameters != b.CTR.Parameters || a.CVR.Parameters != b.CVR.Parameters {
		t.Fatal("test seed affected calibration fit")
	}
	if a.CTR.Raw.N != cfg.TestRows || a.CVR.Raw.N != ds.Splits[2].Clicks || a.CVR.Calibrated.N != a.CVR.Raw.N {
		t.Fatal("incorrect evaluation cohort")
	}
	for _, task := range []CalibrationTask{a.CTR, a.CVR} {
		if task.Parameters.Slope <= 0 || math.Abs(task.Raw.AUC-task.Calibrated.AUC) > 1e-12 {
			t.Fatal("monotone calibration changed ranking", task)
		}
	}
	again, err := Calibrate(ds)
	if err != nil || !reflect.DeepEqual(a, again) {
		t.Fatal("calibration replay drift", err)
	}
}
