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
	GateSHA256        string                   `json:"gate_sha256,omitempty"`
	CalibrationMethod predict.CalibrationMethod `json:"calibration_method,omitempty"`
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

// ProposeFrozenRTB uses the exact BPS emitted by the validated selected
// scorer. The existing policy remains the only bid arithmetic. The gate
// digest identifies the selected calibration; CalibrationSHA256 identifies
// the underlying response artifact's Platt parameters, not a selected map.
func ProposeFrozenRTB(s predict.FrozenRTBScorer, c RTBCandidate) (RTBProposal, error) {
	if c.ID == "" {
		return RTBProposal{}, fmt.Errorf("candidate ID is required")
	}
	p, err := s.Score(c.Features)
	if err != nil {
		return RTBProposal{}, err
	}
	d, err := bidpolicy.ProposeWithShading(bidpolicy.Input{
		CTRBPS: p.CTRBPS, CVRBPS: p.CVRBPS,
		ConversionValueNano: c.ConversionValueNano, MaxBidMicroCPM: c.MaxBidMicroCPM,
		RemainingNano: c.RemainingNano, FloorMicroCPM: int64(c.Features.FloorMicroCPM),
	}, c.ShadingBPS)
	if err != nil {
		return RTBProposal{}, err
	}
	return RTBProposal{
		Candidate: c, ModelSHA256: p.ModelSHA256, CalibrationSHA256: p.CalibrationSHA256,
		GateSHA256: p.GateSHA256, CalibrationMethod: p.Method,
		Scores: predict.CalibratedScores{
			CTR: p.RawCTR, CVR: p.RawCVR, Joint: p.RawCTR * p.RawCVR,
			Calibrated: p.Method != predict.CalibrationIdentity,
			CalibratedCTR: p.CTR, CalibratedCVR: p.CVR, CalibratedJoint: p.Joint,
		},
		Decision: d, NonBillable: true,
	}, nil
}
