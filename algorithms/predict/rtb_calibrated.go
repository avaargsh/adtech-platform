package predict

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const RTBCalibratedArtifactVersion = "rtb-calibrated-model/v1"

// RTBDataSource identifies exactly the used slice, not the entire paired
// report, which may contain other splits and behavior strategies.
type RTBDataSource struct {
	Seed   uint64 `json:"seed"`
	Rows   int    `json:"rows"`
	SHA256 string `json:"rows_sha256"`
	CTRN   int    `json:"ctr_n"`
	CVRN   int    `json:"conditional_cvr_n"`
}

// RTBCalibratedArtifact is a separate schema from ad-calibrated-model/v1.
// It is synthetic offline evidence, not an authenticated deployment grant.
type RTBCalibratedArtifact struct {
	Version            string        `json:"version"`
	FeatureSchema      string        `json:"feature_schema"`
	DatasetVersion     string        `json:"dataset_version"`
	ModelVersion       string        `json:"model_version"`
	CalibrationVersion string        `json:"calibration_version"`
	Training           RTBDataSource `json:"training"`
	Calibration        RTBDataSource `json:"calibration"`
	CalibrationSHA256  string        `json:"calibration_sha256"`
	ModelSHA256        string        `json:"model_sha256"`
	CTR                Model         `json:"ctr"`
	CVR                Model         `json:"conditional_cvr"`
	CTRCalibration     Platt         `json:"ctr_calibration"`
	CVRCalibration     Platt         `json:"conditional_cvr_calibration"`
}

func digestJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func (a RTBCalibratedArtifact) fingerprint() (string, error) {
	return digestJSON(struct {
		FeatureSchema  string
		DatasetVersion string
		ModelVersion   string
		Training       RTBDataSource
		CTR, CVR       Model
	}{a.FeatureSchema, a.DatasetVersion, a.ModelVersion, a.Training, a.CTR, a.CVR})
}

// Calibration identity binds the fitted parameters to the base model and rows.
// As with the model fingerprint, this detects inconsistency, not authenticity.
func (a RTBCalibratedArtifact) calibrationFingerprint() (string, error) {
	return digestJSON(struct {
		CalibrationVersion string
		ModelSHA256        string
		Calibration        RTBDataSource
		CTR, CVR           Platt
	}{a.CalibrationVersion, a.ModelSHA256, a.Calibration, a.CTRCalibration, a.CVRCalibration})
}

func validRTBSource(s RTBDataSource) bool {
	b, err := hex.DecodeString(s.SHA256)
	return err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == s.SHA256 &&
		s.Rows > 0 && s.Rows <= simulator.MaxRequests && s.CTRN == s.Rows &&
		s.CVRN > 0 && s.CVRN < s.CTRN
}

func (a RTBCalibratedArtifact) validate() error {
	if a.Version != RTBCalibratedArtifactVersion || a.FeatureSchema != RTBFeatureSchema ||
		a.DatasetVersion != simulator.ContextDatasetVersion || a.ModelVersion != RTBVersion ||
		a.CalibrationVersion != CalibrationVersion {
		return fmt.Errorf("unsupported RTB calibrated artifact contract")
	}
	if !validRTBSource(a.Training) || !validRTBSource(a.Calibration) ||
		a.Training.Seed == a.Calibration.Seed || a.Training.SHA256 == a.Calibration.SHA256 {
		return fmt.Errorf("invalid RTB training/calibration provenance")
	}
	for _, m := range []Model{a.CTR, a.CVR} {
		if math.IsNaN(m.Constant) || m.Constant <= 0 || m.Constant >= 1 {
			return fmt.Errorf("invalid RTB model constant")
		}
		for _, w := range m.Weights {
			if math.IsNaN(w) || math.Abs(w) > 1000 {
				return fmt.Errorf("invalid RTB model weight")
			}
		}
	}
	fingerprint, err := a.fingerprint()
	if err != nil || fingerprint != a.ModelSHA256 {
		return fmt.Errorf("RTB model fingerprint mismatch")
	}
	if !validPlatt(a.CTRCalibration) || !validPlatt(a.CVRCalibration) {
		return fmt.Errorf("invalid RTB calibration")
	}
	calibrationFingerprint, err := a.calibrationFingerprint()
	if err != nil || calibrationFingerprint != a.CalibrationSHA256 {
		return fmt.Errorf("RTB calibration fingerprint mismatch")
	}
	return nil
}

func EncodeRTBCalibratedArtifact(a RTBCalibratedArtifact) ([]byte, error) {
	if err := a.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(a)
}

func DecodeRTBCalibratedArtifact(raw []byte) (RTBCalibratedArtifact, error) {
	if len(raw) == 0 || len(raw) > MaxCalibratedArtifactBytes {
		return RTBCalibratedArtifact{}, fmt.Errorf("invalid RTB calibrated artifact size")
	}
	var a RTBCalibratedArtifact
	if err := json.Unmarshal(raw, &a); err != nil {
		return RTBCalibratedArtifact{}, err
	}
	canonical, err := EncodeRTBCalibratedArtifact(a)
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return RTBCalibratedArtifact{}, err
	}
	if !bytes.Equal(compact.Bytes(), canonical) {
		return RTBCalibratedArtifact{}, fmt.Errorf("noncanonical RTB calibrated artifact")
	}
	return a, nil
}

func (a RTBCalibratedArtifact) Score(f simulator.PrebidFeatures) (CalibratedScores, error) {
	if err := a.validate(); err != nil {
		return CalibratedScores{}, err
	}
	x, err := rtbFeatures(simulator.DatasetRow{Context: &f.Context, FloorMicroCPM: f.FloorMicroCPM})
	if err != nil {
		return CalibratedScores{}, err
	}
	return a.scoreFeatures(x), nil
}

func (a RTBCalibratedArtifact) scoreFeatures(x [5]float64) CalibratedScores {
	ctr, cvr := probability(a.CTR.Weights, x), probability(a.CVR.Weights, x)
	p, q := a.CTRCalibration.apply(ctr), a.CVRCalibration.apply(cvr)
	return CalibratedScores{CTR: ctr, CVR: cvr, Joint: ctr * cvr, Calibrated: true,
		CalibratedCTR: p, CalibratedCVR: q, CalibratedJoint: p * q}
}

func rtbDataSource(seed uint64, rows []simulator.DatasetRow, ctr, cvr []example) (RTBDataSource, error) {
	digest, err := digestJSON(rows)
	if err != nil {
		return RTBDataSource{}, err
	}
	source := RTBDataSource{Seed: seed, Rows: len(rows), SHA256: digest, CTRN: len(ctr), CVRN: len(cvr)}
	if !validRTBSource(source) {
		return RTBDataSource{}, fmt.Errorf("incomplete RTB observations")
	}
	return source, nil
}

func fitRTBPlatt(model Model, es []example) (Platt, error) {
	p, y := make([]float64, len(es)), make([]bool, len(es))
	for i, e := range es {
		p[i], y[i] = probability(model.Weights, e.x), e.y
	}
	return fitPlatt(p, y)
}

// FitRTBCalibratedArtifact fits LR on the canonical training prefix and
// Platt on all observed rows of a distinct validation seed. No evaluation
// seed is accepted here. Both datasets use the same synthetic behavior policy.
func FitRTBCalibratedArtifact(cfg simulator.Config, validationSeed uint64) (RTBCalibratedArtifact, error) {
	if cfg.Seed == validationSeed {
		return RTBCalibratedArtifact{}, fmt.Errorf("overlapping RTB training and calibration seeds")
	}
	train, err := simulator.BuildObservationDataset(cfg)
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	validationCfg := cfg
	validationCfg.Seed = validationSeed
	validation, err := simulator.BuildObservationDataset(validationCfg)
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	return fitRTBCalibratedSlices(cfg.Seed, validationSeed, train.Rows[:cfg.Requests*3/5], validation.Rows)
}

func fitRTBCalibratedSlices(trainSeed, validationSeed uint64, train, validation []simulator.DatasetRow) (RTBCalibratedArtifact, error) {
	a := RTBCalibratedArtifact{Version: RTBCalibratedArtifactVersion, FeatureSchema: RTBFeatureSchema,
		DatasetVersion: simulator.ContextDatasetVersion, ModelVersion: RTBVersion, CalibrationVersion: CalibrationVersion}
	ctr, cvr, _, err := rtbExamples(train)
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	a.Training, err = rtbDataSource(trainSeed, train, ctr, cvr)
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	a.CTR, err = fitExamples(ctr)
	if err != nil {
		return RTBCalibratedArtifact{}, fmt.Errorf("RTB CTR: %w", err)
	}
	a.CVR, err = fitExamples(cvr)
	if err != nil {
		return RTBCalibratedArtifact{}, fmt.Errorf("RTB CVR: %w", err)
	}
	a.ModelSHA256, err = a.fingerprint()
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	ctr, cvr, _, err = rtbExamples(validation)
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	a.Calibration, err = rtbDataSource(validationSeed, validation, ctr, cvr)
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	a.CTRCalibration, err = fitRTBPlatt(a.CTR, ctr)
	if err != nil {
		return RTBCalibratedArtifact{}, fmt.Errorf("RTB CTR calibration: %w", err)
	}
	a.CVRCalibration, err = fitRTBPlatt(a.CVR, cvr)
	if err != nil {
		return RTBCalibratedArtifact{}, fmt.Errorf("RTB CVR calibration: %w", err)
	}
	a.CalibrationSHA256, err = a.calibrationFingerprint()
	if err != nil {
		return RTBCalibratedArtifact{}, err
	}
	if err := a.validate(); err != nil {
		return RTBCalibratedArtifact{}, err
	}
	return a, nil
}
