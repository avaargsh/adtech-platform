package predict

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

func TestCalibratedArtifactRoundTrip(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(ds)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := Calibrate(ds)
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewCalibratedArtifact(report, cal)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeCalibratedArtifact(a)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := DecodeCalibratedArtifact(raw)
	if err != nil || loaded != a {
		t.Fatal("calibrated artifact round trip", err)
	}
	row := ds.Splits[2].Rows[0]
	got, err := loaded.Score(Context{row.Device, row.Placement, row.Category})
	if err != nil || !got.Calibrated {
		t.Fatal("calibrated score unavailable", got, err)
	}
	x, err := features(row)
	if err != nil {
		t.Fatal(err)
	}
	rawCTR := probability(report.CTR.Model.Weights, x)
	rawCVR := probability(report.CVR.Model.Weights, x)
	if got.CTR != rawCTR || got.CVR != rawCVR ||
		got.CalibratedCTR != cal.CTR.Parameters.apply(rawCTR) ||
		got.CalibratedCVR != cal.CVR.Parameters.apply(rawCVR) ||
		got.CalibratedJoint != got.CalibratedCTR*got.CalibratedCVR {
		t.Fatal("calibrated artifact scoring mismatch", got)
	}
}

func TestRawArtifactDoesNotClaimCalibration(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(ds)
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewArtifact(report)
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Score(Context{"mobile", "feed", "grocery"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if _, exists := fields["calibrated"]; exists {
		t.Fatal("raw artifact falsely claims calibration", string(raw))
	}
}

func TestCalibratedArtifactRejectsInvalidCalibration(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(ds)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := Calibrate(ds)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*CalibrationReport){
		func(c *CalibrationReport) { c.Version = "unknown" },\n\t\tfunc(c *CalibrationReport) { c.ModelSHA256 = "0000000000000000000000000000000000000000000000000000000000000000" },
		func(c *CalibrationReport) { c.Config.TestSeed++ },
		func(c *CalibrationReport) { c.CTR.Parameters.Slope = 0 },
		func(c *CalibrationReport) { c.CVR.Parameters.Slope = -1 },
		func(c *CalibrationReport) { c.CTR.Parameters.Intercept = math.NaN() },
		func(c *CalibrationReport) { c.CVR.Parameters.Slope = math.Inf(1) },
		func(c *CalibrationReport) { c.CTR.CalibrationN = 0 },
	} {
		bad := cal
		mutate(&bad)
		if _, err := NewCalibratedArtifact(report, bad); err == nil {
			t.Fatal("invalid calibration accepted")
		}
	}
}

func TestCalibratedArtifactRejectsMismatchedModel(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil { t.Fatal(err) }
	report, err := Run(ds)
	if err != nil { t.Fatal(err) }
	cal, err := Calibrate(ds)
	if err != nil { t.Fatal(err) }
	report.CTR.Model.Weights[0] += 0.01
	if _, err := NewCalibratedArtifact(report, cal); err == nil {
		t.Fatal("calibration accepted for different model weights")
	}
}
