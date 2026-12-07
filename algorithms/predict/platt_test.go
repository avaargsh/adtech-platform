package predict

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)


func TestModelFingerprintBindsTrainingOnly(t *testing.T) {
	cfg := contextdata.DefaultConfig()
	ctr, cvr := Model{Constant: 0.2}, Model{Constant: 0.3}
	base, err := modelFingerprint(Version, cfg, ctr, cvr)
	if err != nil { t.Fatal(err) }
	for name, mutate := range map[string]func(*contextdata.Config){
		"validation seed": func(c *contextdata.Config) { c.ValidationSeed++ },
		"test seed": func(c *contextdata.Config) { c.TestSeed++ },
		"validation rows": func(c *contextdata.Config) { c.ValidationRows++ },
		"test rows": func(c *contextdata.Config) { c.TestRows++ },
	} {
		t.Run(name, func(t *testing.T) {
			next := cfg
			mutate(&next)
			got, err := modelFingerprint(Version, next, ctr, cvr)
			if err != nil || got != base { t.Fatalf("holdout metadata changed model fingerprint: %v", err) }
		})
	}
	for name, mutate := range map[string]func(*contextdata.Config){
		"training seed": func(c *contextdata.Config) { c.TrainSeed++ },
		"training rows": func(c *contextdata.Config) { c.TrainRows++ },
	} {
		t.Run(name, func(t *testing.T) {
			next := cfg
			mutate(&next)
			got, err := modelFingerprint(Version, next, ctr, cvr)
			if err != nil || got == base { t.Fatalf("training provenance did not change fingerprint: %v", err) }
		})
	}
}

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
	if a.ModelSHA256 == "" || a.ModelSHA256 != b.ModelSHA256 {
		t.Fatal("training model fingerprint changed with holdout seed")
	}
	if a.CTR.Parameters != b.CTR.Parameters || a.CVR.Parameters != b.CVR.Parameters {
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
