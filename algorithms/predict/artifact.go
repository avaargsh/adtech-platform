package predict

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

const ArtifactVersion = "ad-model/v1"
const FeatureSchema = "ad-context/reference-one-hot/v1"
const MaxArtifactBytes = 8192

// Artifact is an offline scoring contract, not an authenticated deployment grant.
type Artifact struct {
	Version        string             `json:"version"`
	FeatureSchema  string             `json:"feature_schema"`
	ModelVersion   string             `json:"model_version"`
	DatasetVersion string             `json:"dataset_version"`
	TrainConfig    contextdata.Config `json:"train_config"`
	CTR            Model              `json:"ctr"`
	CVR            Model              `json:"conditional_cvr"`
}

type Context struct {
	Device string `json:"device"`
	Placement string `json:"placement"`
	Category string `json:"category"`
}
type Scores struct {
	CTR   float64 `json:"pctr"`
	CVR   float64 `json:"pcvr_given_click"`
	Joint float64 `json:"pconversion_given_impression"`
}

func NewArtifact(r Report) (Artifact, error) {
	a := Artifact{ArtifactVersion, FeatureSchema, r.Version, contextdata.Version, r.Config, r.CTR.Model, r.CVR.Model}
	if err := a.validate(); err != nil {
		return Artifact{}, err
	}
	return a, nil
}

func (a Artifact) validate() error {
	if a.Version != ArtifactVersion || a.FeatureSchema != FeatureSchema || a.ModelVersion != Version || a.DatasetVersion != contextdata.Version {
		return fmt.Errorf("unsupported artifact contract")
	}
	c := a.TrainConfig
	if c.TrainSeed == c.ValidationSeed || c.TrainSeed == c.TestSeed || c.ValidationSeed == c.TestSeed {
		return fmt.Errorf("invalid split seeds")
	}
	for _, n := range []int{c.TrainRows, c.ValidationRows, c.TestRows} {
		if n < 1000 || n > 10000 {
			return fmt.Errorf("invalid split size")
		}
	}
	for _, m := range []Model{a.CTR, a.CVR} {
		if math.IsNaN(m.Constant) || m.Constant <= 0 || m.Constant >= 1 {
			return fmt.Errorf("invalid constant")
		}
		for _, w := range m.Weights {
			if math.IsNaN(w) || math.Abs(w) > 1000 {
				return fmt.Errorf("invalid weight")
			}
		}
	}
	return nil
}

// EncodeArtifact emits the canonical JSON encoding (no trailing newline).
func EncodeArtifact(a Artifact) ([]byte, error) {
	if err := a.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(a)
}

// DecodeArtifact accepts only the canonical field order and numeric encoding,
// ignoring insignificant whitespace. Re-encoding rejects unknown, omitted,
// duplicate or null fields and incorrectly sized arrays, even zero defaults.
// This is structural validation, not authenticity or provenance verification.
func DecodeArtifact(raw []byte) (Artifact, error) {
	if len(raw) == 0 || len(raw) > MaxArtifactBytes {
		return Artifact{}, fmt.Errorf("invalid artifact size")
	}
	var a Artifact
	if err := json.Unmarshal(raw, &a); err != nil {
		return Artifact{}, err
	}
	canonical, err := EncodeArtifact(a)
	if err != nil {
		return Artifact{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return Artifact{}, err
	}
	if !bytes.Equal(compact.Bytes(), canonical) {
		return Artifact{}, fmt.Errorf("noncanonical artifact")
	}
	return a, nil
}

// Score accepts only pre-impression categorical features, never outcome labels.
func (a Artifact) Score(c Context) (Scores, error) {
	if err := a.validate(); err != nil {
		return Scores{}, err
	}
	x, err := features(contextdata.Row{Device: c.Device, Placement: c.Placement, Category: c.Category})
	if err != nil {
		return Scores{}, err
	}
	ctr, cvr := probability(a.CTR.Weights, x), probability(a.CVR.Weights, x)
	return Scores{ctr, cvr, ctr * cvr}, nil
}
