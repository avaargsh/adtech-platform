// Package datasets exports a strictly synthetic, policy-specific observation
// dataset from a replay-verified simulator report. It is not a live event sink.
package datasets

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"reflect"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	Version        = "rtb-dataset/v1"
	MinRequests    = 10
	MaxSourceBytes = 32 << 20
)

type Split string

const (
	Train      Split = "train"
	Validation Split = "validation"
	Test       Split = "test"
)

// Features is an explicit pre-auction allowlist. The simulator's oracle pCTR
// and pCVR are not learnable features, and market quotes are post-bid evidence.
type Features struct {
	FloorMicroCPM auction.Price `json:"floor_micro_cpm"`
}

type Outcome struct {
	Impression bool  `json:"impression"`
	Click      *bool `json:"click"`
	Conversion *bool `json:"conversion"`
}

// Audit is not a model input. It records the observed decisions and spend
// for reconciliation, including losses without focal response labels.
type Audit struct {
	CandidateMicroCPM     auction.Price `json:"candidate_micro_cpm"`
	AdmittedMicroCPM      auction.Price `json:"admitted_micro_cpm"`
	BudgetBlocked         bool          `json:"budget_blocked"`
	WinnerID              string        `json:"winner_id"`
	ClearingPriceMicroCPM auction.Price `json:"clearing_price_micro_cpm"`
	ChargeNano            int64         `json:"charge_nano"`
	RemainingNano         int64         `json:"remaining_nano"`
}

type Row struct {
	RequestID string   `json:"request_id"`
	Ordinal   int      `json:"ordinal"`
	Split     Split    `json:"split"`
	Features  Features `json:"features"`
	Outcome   Outcome  `json:"outcome"`
	Audit     Audit    `json:"audit"`
}

type SplitStats struct {
	Split          Split `json:"split"`
	Requests       int   `json:"requests"`
	Impressions    int   `json:"impressions"`
	Clicks         int   `json:"clicks"`
	Conversions    int   `json:"conversions"`
	SpendNano      int64 `json:"spend_nano"`
	CTRBothClasses bool  `json:"ctr_both_classes"`
	CVRBothClasses bool  `json:"cvr_both_classes"`
}

type Manifest struct {
	SchemaVersion  string             `json:"schema_version"`
	SourceVersion  string             `json:"source_version"`
	SourceSHA256   string             `json:"source_sha256"`
	ScenarioSHA256 string             `json:"scenario_sha256"`
	Currency       string             `json:"currency"`
	CampaignID     string             `json:"campaign_id"`
	Strategy       simulator.Strategy `json:"strategy"`
	Config         simulator.Config   `json:"config"`
	Splits         []SplitStats       `json:"splits"`
}

type Dataset struct {
	Manifest Manifest `json:"manifest"`
	Rows     []Row    `json:"rows"`
}

// Decode accepts simulator/v1's canonical JSON representation, with arbitrary
// JSON whitespace. It rejects duplicate, missing, reordered or unknown fields
// rather than silently defaulting a missing boolean to a false label.
func Decode(input io.Reader) (simulator.Report, error) {
	raw, err := io.ReadAll(io.LimitReader(input, MaxSourceBytes+1))
	if err != nil {
		return simulator.Report{}, fmt.Errorf("read report: %w", err)
	}
	if len(raw) > MaxSourceBytes {
		return simulator.Report{}, fmt.Errorf("source report exceeds %d bytes", MaxSourceBytes)
	}
	var report simulator.Report
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		return simulator.Report{}, fmt.Errorf("decode report: %w", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return simulator.Report{}, fmt.Errorf("invalid report JSON: %w", err)
	}
	canonical, err := json.Marshal(report)
	if err != nil {
		return simulator.Report{}, err
	}
	if !bytes.Equal(compact.Bytes(), canonical) {
		return simulator.Report{}, fmt.Errorf("report must use canonical rtb-sim JSON fields and order")
	}
	return report, nil
}

// Build verifies both strategies against a deterministic replay before
// extracting exactly one policy. It does not authenticate an external source.
func Build(report simulator.Report, strategy simulator.Strategy) (Dataset, error) {
	if report.Version != simulator.Version {
		return Dataset{}, fmt.Errorf("unsupported source version %q", report.Version)
	}
	if strategy != simulator.Fixed && strategy != simulator.ExpectedValue {
		return Dataset{}, fmt.Errorf("select one supported strategy")
	}
	if report.Config.Requests < MinRequests || report.Config.Requests > simulator.MaxRequests {
		return Dataset{}, fmt.Errorf("dataset requests must be in [%d,%d]", MinRequests, simulator.MaxRequests)
	}
	expected, err := simulator.Run(report.Config)
	if err != nil {
		return Dataset{}, fmt.Errorf("replay source: %w", err)
	}
	if !reflect.DeepEqual(report, expected) {
		return Dataset{}, fmt.Errorf("source report does not match deterministic replay")
	}
	canonical, err := json.Marshal(report)
	if err != nil {
		return Dataset{}, err
	}
	digest := sha256.Sum256(canonical)
	ds := Dataset{
		Manifest: Manifest{
			SchemaVersion: Version, SourceVersion: report.Version,
			SourceSHA256: hex.EncodeToString(digest[:]), ScenarioSHA256: report.ScenarioSHA256,
			Currency: report.Currency, CampaignID: report.CampaignID, Strategy: strategy, Config: report.Config,
			Splits: []SplitStats{{Split: Train}, {Split: Validation}, {Split: Test}},
		},
		Rows: make([]Row, 0, report.Config.Requests),
	}
	selected := report.Results[0]
	if strategy == simulator.ExpectedValue {
		selected = report.Results[1]
	}
	trainEnd := report.Config.Requests * 70 / 100
	validationEnd := report.Config.Requests * 85 / 100
	for i, d := range selected.Decisions {
		splitIdx := 0
		if i >= validationEnd {
			splitIdx = 2
		} else if i >= trainEnd {
			splitIdx = 1
		}
		stats := &ds.Manifest.Splits[splitIdx]
		row := Row{
			RequestID: d.Traffic.RequestID, Ordinal: i + 1, Split: stats.Split,
			Features: Features{FloorMicroCPM: d.Traffic.FloorMicroCPM},
			Outcome:  Outcome{Impression: d.Impression},
			Audit: Audit{
				CandidateMicroCPM: d.CandidateMicroCPM, AdmittedMicroCPM: d.AdmittedMicroCPM,
				BudgetBlocked: d.BudgetBlocked, WinnerID: d.WinnerID,
				ClearingPriceMicroCPM: d.ClearingPriceMicroCPM, ChargeNano: d.ChargeNano,
				RemainingNano: d.RemainingNano,
			},
		}
		stats.Requests++
		stats.SpendNano += d.ChargeNano
		if d.Impression {
			stats.Impressions++
			click := d.Click
			row.Outcome.Click = &click
			if click {
				stats.Clicks++
				conversion := d.Conversion
				row.Outcome.Conversion = &conversion
				if conversion {
					stats.Conversions++
				}
			}
		}
		ds.Rows = append(ds.Rows, row)
	}
	for i := range ds.Manifest.Splits {
		stats := &ds.Manifest.Splits[i]
		stats.CTRBothClasses = stats.Clicks > 0 && stats.Clicks < stats.Impressions
		stats.CVRBothClasses = stats.Conversions > 0 && stats.Conversions < stats.Clicks
	}
	return ds, nil
}
