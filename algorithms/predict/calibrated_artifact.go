package predict

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

const CalibratedArtifactVersion = "ad-calibrated-model/v1"
const MaxCalibratedArtifactBytes = 16384

type CalibrationBundle struct {
	Version     string  `json:"version"`
	ModelSHA256 string  `json:"model_sha256"`
	CTR         Platt   `json:"ctr"`
	CVR         Platt   `json:"conditional_cvr"`
	CTRN        int     `json:"ctr_calibration_n"`
	CVRN        int     `json:"cvr_calibration_n"`
}

// CalibratedArtifact is an offline model plus validation-fitted calibration.
// It does not assert artifact authenticity or grant production authority.
type CalibratedArtifact struct {
	Version     string            `json:"version"`
	Base        Artifact          `json:"base"`
	Calibration CalibrationBundle `json:"calibration"`
}

type CalibratedScores struct {
	CTR             float64 `json:"raw_pctr"`
	CVR             float64 `json:"raw_pcvr_given_click"`
	Joint           float64 `json:"raw_pconversion_given_impression"`
	Calibrated      bool    `json:"calibrated"`
	CalibratedCTR   float64 `json:"pctr"`
	CalibratedCVR   float64 `json:"pcvr_given_click"`
	CalibratedJoint float64 `json:"pconversion_given_impression"`
}

func NewCalibratedArtifact(report Report, calibration CalibrationReport) (CalibratedArtifact, error) {
	if report.Version != Version || calibration.Version != CalibrationVersion || report.Config != calibration.Config {
		return CalibratedArtifact{}, fmt.Errorf("model and calibration provenance mismatch")
	}
	fingerprint, err := modelFingerprint(report.Version, report.Config, report.CTR.Model, report.CVR.Model)
	if err != nil || calibration.ModelSHA256 != fingerprint {
		return CalibratedArtifact{}, fmt.Errorf("calibration model fingerprint mismatch")
	}
	base, err := NewArtifact(report)
	if err != nil {
		return CalibratedArtifact{}, err
	}
	a := CalibratedArtifact{
		Version: CalibratedArtifactVersion,
		Base: base,
		Calibration: CalibrationBundle{
			Version: calibration.Version,
			ModelSHA256: calibration.ModelSHA256,
			CTR: calibration.CTR.Parameters,
			CVR: calibration.CVR.Parameters,
			CTRN: calibration.CTR.CalibrationN,
			CVRN: calibration.CVR.CalibrationN,
		},
	}
	if err := a.validate(); err != nil {
		return CalibratedArtifact{}, err
	}
	return a, nil
}

func validPlatt(p Platt) bool {
	return !math.IsNaN(p.Intercept) && !math.IsInf(p.Intercept, 0) &&
		!math.IsNaN(p.Slope) && !math.IsInf(p.Slope, 0) &&
		math.Abs(p.Intercept) <= 1000 && p.Slope > 0 && p.Slope <= 1000
}

func (a CalibratedArtifact) validate() error {
	if a.Version != CalibratedArtifactVersion {
		return fmt.Errorf("unsupported calibrated artifact version")
	}
	if err := a.Base.validate(); err != nil {
		return err
	}
	c := a.Calibration
	fingerprint, err := modelFingerprint(a.Base.ModelVersion, a.Base.TrainConfig, a.Base.CTR, a.Base.CVR)
	if err != nil || c.ModelSHA256 != fingerprint {
		return fmt.Errorf("calibration model fingerprint mismatch")
	}
	if c.Version != CalibrationVersion || !validPlatt(c.CTR) || !validPlatt(c.CVR) ||
		c.CTRN != a.Base.TrainConfig.ValidationRows || c.CVRN <= 0 || c.CVRN > c.CTRN {
		return fmt.Errorf("invalid calibration bundle")
	}
	return nil
}

func EncodeCalibratedArtifact(a CalibratedArtifact) ([]byte, error) {
	if err := a.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(a)
}

func DecodeCalibratedArtifact(raw []byte) (CalibratedArtifact, error) {
	if len(raw) == 0 || len(raw) > MaxCalibratedArtifactBytes {
		return CalibratedArtifact{}, fmt.Errorf("invalid calibrated artifact size")
	}
	var a CalibratedArtifact
	if err := json.Unmarshal(raw, &a); err != nil {
		return CalibratedArtifact{}, err
	}
	canonical, err := EncodeCalibratedArtifact(a)
	if err != nil {
		return CalibratedArtifact{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return CalibratedArtifact{}, err
	}
	if !bytes.Equal(compact.Bytes(), canonical) {
		return CalibratedArtifact{}, fmt.Errorf("noncanonical calibrated artifact")
	}
	return a, nil
}

func (a CalibratedArtifact) Score(c Context) (CalibratedScores, error) {
	if err := a.validate(); err != nil {
		return CalibratedScores{}, err
	}
	raw, err := a.Base.Score(c)
	if err != nil {
		return CalibratedScores{}, err
	}
	ctr := a.Calibration.CTR.apply(raw.CTR)
	cvr := a.Calibration.CVR.apply(raw.CVR)
	return CalibratedScores{
		CTR: raw.CTR, CVR: raw.CVR, Joint: raw.Joint,
		Calibrated: true, CalibratedCTR: ctr, CalibratedCVR: cvr,
		CalibratedJoint: ctr * cvr,
	}, nil
}
