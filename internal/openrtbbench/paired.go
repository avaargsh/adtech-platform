package openrtbbench

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

const PairVersion = "synthetic-paired-model-benchmark/v1"
const MaxPairs = 4

const pairValueNano int64 = 100_000_000_000
const pairDevice = "mobile"

type Pair struct {
	First      string `json:"first"`
	Fixed      Report `json:"fixed"`
	Model      Report `json:"model"`
	Comparable bool   `json:"comparable"`
}

type PairedReport struct {
	Version             string        `json:"version"`
	ModelSHA256         string        `json:"model_sha256"`
	CalibrationSHA256   string        `json:"calibration_sha256"`
	FeatureSchema       string        `json:"feature_schema"`
	Device              string        `json:"device"`
	FloorMicroCPM       auction.Price `json:"floor_micro_cpm"`
	WinnerAdapterID     string        `json:"expected_winner_adapter_id"`
	WinnerPriceMicroCPM auction.Price `json:"expected_winner_price_micro_cpm"`
	ConversionValueNano int64         `json:"conversion_value_nano"`
	ShadingBPS          int64         `json:"shading_bps"`
	Pairs               []Pair        `json:"pairs"`
}

func modelScenarios(c Config, a predict.RTBCalibratedArtifact) ([]openrtbdemo.Scenario, error) {
	scenarios := fixedScenarios(c)
	for i := range scenarios {
		s := &scenarios[i]
		q := s.Quote
		m := openrtbdemo.ModelQuote{
			Artifact: a, Device: pairDevice, BidID: q.BidID,
			ConversionValueNano: pairValueNano,
			MaxBidMicroCPM: int64(q.Price), RemainingNano: int64(q.Price), ShadingBPS: 10000,
		}
		p, err := addecision.ProposeRTB(a, addecision.RTBCandidate{
			ID: m.BidID,
			Features: simulator.PrebidFeatures{
				Context: simulator.ObservableContext{Device: pairDevice, Placement: "banner"},
				FloorMicroCPM: 1000000,
			},
			ConversionValueNano: m.ConversionValueNano, MaxBidMicroCPM: m.MaxBidMicroCPM,
			RemainingNano: m.RemainingNano, ShadingBPS: m.ShadingBPS,
		})
		if err != nil || p.Decision.Reason != addecision.Eligible || p.Decision.BidMicroCPM != int64(q.Price) {
			return nil, fmt.Errorf("model quote parity failed for adapter %s", s.AdapterID)
		}
		s.Model, s.Quote = &m, nil
	}
	return scenarios, nil
}

func complete(r Report) bool {
	return r.Attempts == r.Config.Requests && r.Candidate.Count == r.Attempts && r.TimedOut == 0
}

// RunPaired measures identical closed-loop requests and quote amounts with
// the same worker/slot settings. The artifact is decoded and quote parity
// checked before any timing. One model backs all model-mode DSPs. No training
// or evidence serialization is included. The overall deadline covers all pairs.
func RunPaired(parent context.Context, c Config, raw []byte, pairs int) (PairedReport, error) {
	if !c.valid() || c.NoBid || !bounded(pairs, MaxPairs) || c.Requests > MaxRequests/pairs/2 {
		return PairedReport{}, errors.New("invalid paired benchmark configuration")
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(c.DeadlineMS)*time.Millisecond)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return PairedReport{}, err
	}
	a, err := predict.DecodeRTBCalibratedArtifact(raw)
	if err != nil {
		return PairedReport{}, err
	}
	model, err := modelScenarios(c, a)
	if err != nil {
		return PairedReport{}, err
	}
	fixed := fixedScenarios(c)
	r := PairedReport{
		Version: PairVersion, ModelSHA256: a.ModelSHA256, CalibrationSHA256: a.CalibrationSHA256,
		FeatureSchema: a.FeatureSchema, Device: pairDevice, FloorMicroCPM: 1000000,
		WinnerAdapterID: fmt.Sprintf("dsp-%02d", c.DSPs-1), WinnerPriceMicroCPM: auction.Price(1000000+c.DSPs-1),
		ConversionValueNano: pairValueNano, ShadingBPS: 10000, Pairs: make([]Pair, 0, pairs),
	}
	for i := 0; i < pairs; i++ {
		p := Pair{First: "fixed"}
		if i%2 == 0 {
			p.Fixed, err = runScenarios(ctx, c, fixed)
			if err == nil {
				p.Model, err = runScenarios(ctx, c, model)
			}
		} else {
			p.First = "model"
			p.Model, err = runScenarios(ctx, c, model)
			if err == nil {
				p.Fixed, err = runScenarios(ctx, c, fixed)
			}
		}
		if err != nil {
			return PairedReport{}, err
		}
		p.Comparable = complete(p.Fixed) && complete(p.Model)
		r.Pairs = append(r.Pairs, p)
	}
	if err := ctx.Err(); err != nil {
		return PairedReport{}, err
	}
	return r, nil
}
