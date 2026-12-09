package openrtbdemo

import (
	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
)

// ModelQuote holds trusted synthetic configuration, not request-supplied
// model identity or financial authorization. The artifact is a value type.
type ModelQuote struct {
	Artifact            predict.RTBCalibratedArtifact
	Frozen              *predict.FrozenRTBScorer
	Device              string
	BidID               string
	ConversionValueNano int64
	MaxBidMicroCPM      int64
	RemainingNano       int64
	ShadingBPS          int64
}

func (m ModelQuote) propose(floor auction.Price) (addecision.RTBProposal, error) {
	c := addecision.RTBCandidate{
		ID: m.BidID,
		Features: simulator.PrebidFeatures{
			Context: simulator.ObservableContext{Device: m.Device, Placement: "banner"},
			FloorMicroCPM: floor,
		},
		ConversionValueNano: m.ConversionValueNano,
		MaxBidMicroCPM: m.MaxBidMicroCPM,
		RemainingNano: m.RemainingNano,
		ShadingBPS: m.ShadingBPS,
	}
	if m.Frozen != nil {
		if m.Artifact != (predict.RTBCalibratedArtifact{}) {
			return addecision.RTBProposal{}, ErrConfig
		}
		return addecision.ProposeFrozenRTB(*m.Frozen, c)
	}
	return addecision.ProposeRTB(m.Artifact, c)
}

func (m ModelQuote) quote(r demand.Request) (addecision.RTBProposal, *demand.Quote, error) {
	if r.Auction.Currency != "USD" {
		return addecision.RTBProposal{}, nil, ErrRequest
	}
	p, err := m.propose(r.Auction.Floor)
	if err != nil {
		return addecision.RTBProposal{}, nil, err
	}
	if p.Decision.Reason != addecision.Eligible {
		return p, nil, nil
	}
	return p, &demand.Quote{
		BidID: m.BidID, Currency: "USD", Price: auction.Price(p.Decision.BidMicroCPM),
	}, nil
}
