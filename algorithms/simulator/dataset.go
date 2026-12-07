package simulator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const DatasetVersion = "rtb-dataset/v1"
const ContextDatasetVersion = "rtb-dataset/v2"

// DatasetRow records observation, not counterfactual outcomes. A nil label
// means unobserved, never a negative. Floor and optional context are candidate features;
// request ID and split are metadata, and labels must not be used as features.
type DatasetRow struct {
	Context                   *ObservableContext `json:"context,omitempty"`
	RequestID                 string             `json:"request_id"`
	Split                     string             `json:"split"`
	FloorMicroCPM             auction.Price      `json:"floor_micro_cpm"`
	Click                     *bool              `json:"click"`
	ConversionGivenClick      *bool              `json:"conversion_given_click"`
	ConversionGivenImpression *bool              `json:"conversion_given_impression"`
}

// DatasetSplit records observed coverage and synthetic spend, not model inputs.
type DatasetSplit struct {
	Split          string `json:"split"`
	Requests       int    `json:"requests"`
	Impressions    int    `json:"impressions"`
	Clicks         int    `json:"clicks"`
	Conversions    int    `json:"conversions"`
	SpendNano      int64  `json:"spend_nano"`
	CTRBothClasses bool   `json:"ctr_both_classes"`
	CVRBothClasses bool   `json:"cvr_both_classes"`
}

type Dataset struct {
	Version        string         `json:"version"`
	SourceVersion  string         `json:"source_version"`
	ScenarioSHA256 string         `json:"scenario_sha256"`
	SourceSHA256   string         `json:"source_sha256"`
	Currency       string         `json:"currency"`
	CampaignID     string         `json:"campaign_id"`
	Config         Config         `json:"config"`
	Strategy       Strategy       `json:"strategy"`
	Splits         []DatasetSplit `json:"splits"`
	Rows           []DatasetRow   `json:"rows"`
}

func label(v bool) *bool {
	return &v
}

// BuildDataset regenerates an experiment from its configuration and exports
// exactly one behavior strategy. It never combines duplicated paired outcomes
// or exposes oracle probabilities, competing bids or latent loss labels.
// Ordered 60/20/20 splits are by synthetic request position, not event time.
// V1 validates label plumbing. V2 adds a controlled synthetic context signal.
func BuildDataset(cfg Config, strategy Strategy) (Dataset, error) {
	if err := validateDatasetRequest(cfg, strategy); err != nil {
		return Dataset{}, err
	}
	report, err := Run(cfg)
	if err != nil {
		return Dataset{}, err
	}
	return datasetFromReplay(report, strategy)
}

func validateDatasetRequest(cfg Config, strategy Strategy) error {
	if strategy != Fixed && strategy != ExpectedValue {
		return fmt.Errorf("unknown dataset strategy %q", strategy)
	}
	if cfg.Requests < 5 || cfg.Requests > MaxRequests {
		return fmt.Errorf("dataset requires 5 to %d requests", MaxRequests)
	}
	return nil
}

// datasetFromReplay accepts only a report just generated and validated by Run.
func datasetFromReplay(report Report, strategy Strategy) (Dataset, error) {
	cfg := report.Config
	raw, err := json.Marshal(report)
	if err != nil {
		return Dataset{}, err
	}
	digest := sha256.Sum256(raw)
	dataset := Dataset{
		Version: DatasetVersion, SourceVersion: report.Version,
		ScenarioSHA256: report.ScenarioSHA256, SourceSHA256: hex.EncodeToString(digest[:]), Currency: report.Currency,
		CampaignID: report.CampaignID, Config: cfg, Strategy: strategy,
		Splits: []DatasetSplit{{Split: "train"}, {Split: "validation"}, {Split: "test"}},
		Rows:   make([]DatasetRow, 0, cfg.Requests),
	}
	if report.Version == ContextVersion {
		dataset.Version = ContextDatasetVersion
	}
	for _, result := range report.Results {
		if result.Strategy != strategy {
			continue
		}
		for i, d := range result.Decisions {
			splitIndex := 2
			if i < cfg.Requests*3/5 {
				splitIndex = 0
			} else if i < cfg.Requests*4/5 {
				splitIndex = 1
			}
			stats := &dataset.Splits[splitIndex]
			row := DatasetRow{Context: d.Traffic.Context, RequestID: d.Traffic.RequestID, Split: stats.Split, FloorMicroCPM: d.Traffic.FloorMicroCPM}
			stats.Requests++
			stats.SpendNano += d.ChargeNano
			if d.Impression {
				stats.Impressions++
				row.Click = label(d.Click)
				row.ConversionGivenImpression = label(d.Conversion)
				if d.Click {
					stats.Clicks++
					row.ConversionGivenClick = label(d.Conversion)
					if d.Conversion {
						stats.Conversions++
					}
				}
			}
			dataset.Rows = append(dataset.Rows, row)
		}
		for i := range dataset.Splits {
			stats := &dataset.Splits[i]
			stats.CTRBothClasses = stats.Clicks > 0 && stats.Clicks < stats.Impressions
			stats.CVRBothClasses = stats.Conversions > 0 && stats.Conversions < stats.Clicks
		}
		return dataset, nil
	}
	return Dataset{}, fmt.Errorf("strategy absent from simulator report")
}
