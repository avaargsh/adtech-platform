package addecision

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/algorithms/bidpolicy"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

// RTBCandidate is deliberately separate from the legacy context model schema.
// RemainingNano is a synthetic snapshot, not an authorization or reservation.
type RTBCandidate struct {
	ID                  string                   `json:"id"`
	Features            simulator.PrebidFeatures `json:"features"`
	ConversionValueNano int64                    `json:"conversion_value_nano"`
	MaxBidMicroCPM      int64                    `json:"max_bid_micro_cpm"`
	RemainingNano       int64                    `json:"remaining_nano"`
	ShadingBPS          int64                    `json:"shading_bps"`
}

type RTBProposal struct {
	Candidate         RTBCandidate             `json:"candidate"`
	ModelSHA256       string                   `json:"model_sha256"`
	CalibrationSHA256 string                   `json:"calibration_sha256"`
	Scores            predict.CalibratedScores `json:"scores"`
	Decision          bidpolicy.Decision       `json:"decision"`
	NonBillable       bool                     `json:"non_billable"`
}

// ProposeRTB uses the existing Platt-calibrated RTB baseline and conservative
// integer bid policy. It is not the separate calibration-selection gate and
// does not authorize spending, delivery or billing.
func ProposeRTB(a predict.RTBCalibratedArtifact, c RTBCandidate) (RTBProposal, error) {
	if c.ID == "" {
		return RTBProposal{}, fmt.Errorf("candidate ID is required")
	}
	s, err := a.Score(c.Features)
	if err != nil {
		return RTBProposal{}, err
	}
	d, err := bidpolicy.ProposeScoresWithShading(predict.Scores{
		CTR: s.CalibratedCTR, CVR: s.CalibratedCVR, Joint: s.CalibratedJoint,
	}, c.ConversionValueNano, c.MaxBidMicroCPM, c.RemainingNano,
		int64(c.Features.FloorMicroCPM), c.ShadingBPS)
	if err != nil {
		return RTBProposal{}, err
	}
	return RTBProposal{
		Candidate: c, ModelSHA256: a.ModelSHA256,
		CalibrationSHA256: a.CalibrationSHA256, Scores: s,
		Decision: d, NonBillable: true,
	}, nil
}
