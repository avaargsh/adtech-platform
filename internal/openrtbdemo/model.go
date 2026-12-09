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
	Device              string
	BidID               string
	ConversionValueNano int64
	MaxBidMicroCPM      int64
	RemainingNano       int64
	ShadingBPS          int64
}

func (m ModelQuote) propose(floor auction.Price) (addecision.RTBProposal, error) {
	return addecision.ProposeRTB(m.Artifact, addecision.RTBCandidate{
		ID: m.BidID,
		Features: simulator.PrebidFeatures{
			Context: simulator.ObservableContext{Device: m.Device, Placement: "banner"},
			FloorMicroCPM: floor,
		},
		ConversionValueNano: m.ConversionValueNano,
		MaxBidMicroCPM: m.MaxBidMicroCPM,
		RemainingNano: m.RemainingNano,
		ShadingBPS: m.ShadingBPS,
	})
}

func (m ModelQuote) quote(r demand.Request) (*demand.Quote, error) {
	if r.Auction.Currency != "USD" {
		return nil, ErrRequest
	}
	p, err := m.propose(r.Auction.Floor)
	if err != nil {
		return nil, err
	}
	if p.Decision.Reason != addecision.Eligible {
		return nil, nil
	}
	return &demand.Quote{
		BidID: m.BidID, Currency: "USD", Price: auction.Price(p.Decision.BidMicroCPM),
	}, nil
}
