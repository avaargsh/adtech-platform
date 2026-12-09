package openrtbdemo

import (
	"context"
	"errors"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
)

const ModelEvidenceVersion = "synthetic-model-auction/v1"

type ModelEvidence struct {
	AdapterID string                 `json:"adapter_id"`
	Proposal addecision.RTBProposal `json:"proposal"`
	ResponseStatus int               `json:"response_status"`
	Quote *Candidate                 `json:"quote"`
}

type EvidenceResult struct {
	Version string        `json:"version"`
	Auction Result        `json:"auction"`
	Model ModelEvidence   `json:"model"`
}

type modelEvidenceKey struct{}

// RunWithModelEvidence captures the exact proposal and decoded quote used by
// the one configured model DSP. It never recomputes the proposal for reporting.
// Incomplete, timed-out or missing evidence fails closed. The recorder is
// invocation-local and buffered, so late bidders cannot block or cross requests.
func (f *Fixture) RunWithModelEvidence(ctx context.Context, data []byte) (EvidenceResult, error) {
	if f.modelCount != 1 {
		return EvidenceResult{}, errors.New("evidence requires exactly one model DSP")
	}
	ch := make(chan ModelEvidence, 1)
	r, err := f.Run(context.WithValue(ctx, modelEvidenceKey{}, ch), data)
	if err != nil {
		return EvidenceResult{}, err
	}
	if r.TimedOut {
		return EvidenceResult{}, errors.New("incomplete model auction")
	}
	select {
	case e := <-ch:
		if r.Winner != nil && r.Winner.AdapterID == e.AdapterID &&
			(e.Quote == nil || *r.Winner != *e.Quote) {
			return EvidenceResult{}, errors.New("model winner evidence mismatch")
		}
		if e.Quote != nil && r.Winner == nil {
			return EvidenceResult{}, errors.New("model quote missing from clearing")
		}
		if err := ctx.Err(); err != nil {
			return EvidenceResult{}, err
		}
		return EvidenceResult{Version: ModelEvidenceVersion, Auction: r, Model: e}, nil
	default:
		return EvidenceResult{}, errors.New("missing model proposal evidence")
	}
}
