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

const FrozenPairVersion = "synthetic-paired-frozen-benchmark/v1"

type FrozenPair struct {
	First      string `json:"first"`
	Platt      Report `json:"platt"`
	Frozen     Report `json:"frozen"`
	Comparable bool   `json:"comparable"`
}

type FrozenPairedReport struct {
	Version             string                    `json:"version"`
	ModelSHA256         string                    `json:"model_sha256"`
	CalibrationSHA256   string                    `json:"calibration_sha256"`
	GateSHA256          string                    `json:"gate_sha256"`
	FeatureSchema       string                    `json:"feature_schema"`
	BaselineMethod      predict.CalibrationMethod `json:"baseline_method"`
	FrozenMethod        predict.CalibrationMethod `json:"frozen_method"`
	SameCalibration     bool                      `json:"same_calibration"`
	Device              string                    `json:"device"`
	FloorMicroCPM       auction.Price             `json:"floor_micro_cpm"`
	WinnerAdapterID     string                    `json:"expected_winner_adapter_id"`
	WinnerPriceMicroCPM auction.Price             `json:"expected_winner_price_micro_cpm"`
	ConversionValueNano int64                     `json:"conversion_value_nano"`
	ShadingBPS          int64                     `json:"shading_bps"`
	Pairs               []FrozenPair              `json:"pairs"`
}

// Reuse the baseline scenario construction and its quote parity check.
// Both paths use the exact model artifact contained in the same bundle.
func frozenScenarios(c Config, baseline []openrtbdemo.Scenario, scorer predict.FrozenRTBScorer) ([]openrtbdemo.Scenario, error) {
	scenarios := append([]openrtbdemo.Scenario(nil), baseline...)
	for i := range scenarios {
		s := &scenarios[i]
		m := *s.Model
		m.Artifact = predict.RTBCalibratedArtifact{}
		m.Frozen = &scorer
		p, err := addecision.ProposeFrozenRTB(scorer, addecision.RTBCandidate{
			ID: m.BidID,
			Features: simulator.PrebidFeatures{
				Context: simulator.ObservableContext{Device: pairDevice, Placement: "banner"},
				FloorMicroCPM: 1000000,
			},
			ConversionValueNano: m.ConversionValueNano,
			MaxBidMicroCPM:      m.MaxBidMicroCPM,
			RemainingNano:       m.RemainingNano,
			ShadingBPS:          m.ShadingBPS,
		})
		if err != nil || p.Decision.Reason != addecision.Eligible ||
			p.Decision.BidMicroCPM != int64(1000000+i) {
			return nil, fmt.Errorf("frozen quote parity failed for adapter %s", s.AdapterID)
		}
		s.Model = &m
	}
	return scenarios, nil
}

// RunFrozenPaired compares the actual baseline and frozen bid paths through
// the existing auction harness. Decode, scorer construction, quote parity
// checks and warmup are outside measured phases. Different selected methods
// are explicitly reported: timing is not an isolated validation-cost measure.
func RunFrozenPaired(parent context.Context, c Config, raw []byte, pairs int) (FrozenPairedReport, error) {
	if !c.valid() || c.NoBid || !bounded(pairs, MaxPairs) || c.Requests > MaxRequests/pairs/2 {
		return FrozenPairedReport{}, errors.New("invalid frozen benchmark configuration")
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(c.DeadlineMS)*time.Millisecond)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return FrozenPairedReport{}, err
	}
	b, err := predict.DecodeFrozenRTBBundle(raw)
	if err != nil {
		return FrozenPairedReport{}, err
	}
	scorer, err := predict.NewFrozenRTBScorer(b)
	if err != nil {
		return FrozenPairedReport{}, err
	}
	baseline, err := modelScenarios(c, b.Artifact)
	if err != nil {
		return FrozenPairedReport{}, err
	}
	frozen, err := frozenScenarios(c, baseline, scorer)
	if err != nil {
		return FrozenPairedReport{}, err
	}
	r := FrozenPairedReport{
		Version: FrozenPairVersion, ModelSHA256: b.Artifact.ModelSHA256,
		CalibrationSHA256: b.Artifact.CalibrationSHA256, GateSHA256: b.Gate.SHA256,
		FeatureSchema: b.Artifact.FeatureSchema, BaselineMethod: predict.CalibrationPlatt,
		FrozenMethod: b.Gate.Selected, SameCalibration: b.Gate.Selected == predict.CalibrationPlatt,
		Device: pairDevice, FloorMicroCPM: 1000000,
		WinnerAdapterID: fmt.Sprintf("dsp-%02d", c.DSPs-1), WinnerPriceMicroCPM: auction.Price(1000000 + c.DSPs - 1),
		ConversionValueNano: pairValueNano, ShadingBPS: 10000, Pairs: make([]FrozenPair, 0, pairs),
	}
	for i := 0; i < pairs; i++ {
		p := FrozenPair{First: "platt"}
		if i%2 == 0 {
			p.Platt, err = runScenarios(ctx, c, baseline)
			if err == nil {
				p.Frozen, err = runScenarios(ctx, c, frozen)
			}
		} else {
			p.First = "frozen"
			p.Frozen, err = runScenarios(ctx, c, frozen)
			if err == nil {
				p.Platt, err = runScenarios(ctx, c, baseline)
			}
		}
		if err != nil {
			return FrozenPairedReport{}, err
		}
		p.Comparable = complete(p.Platt) && complete(p.Frozen)
		r.Pairs = append(r.Pairs, p)
	}
	if err := ctx.Err(); err != nil {
		return FrozenPairedReport{}, err
	}
	return r, nil
}
