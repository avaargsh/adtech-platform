package simulator

import (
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

type Dataset struct {
	Version        string       `json:"version"`
	SourceVersion  string       `json:"source_version"`
	ScenarioSHA256 string       `json:"scenario_sha256"`
	Currency       string       `json:"currency"`
	CampaignID     string       `json:"campaign_id"`
	Config         Config       `json:"config"`
	Strategy       Strategy     `json:"strategy"`
	Rows           []DatasetRow `json:"rows"`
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
	if strategy != Fixed && strategy != ExpectedValue {
		return Dataset{}, fmt.Errorf("unknown dataset strategy %q", strategy)
	}
	if cfg.Requests < 5 {
		return Dataset{}, fmt.Errorf("dataset requires at least five requests")
	}
	report, err := Run(cfg)
	if err != nil {
		return Dataset{}, err
	}
	dataset := Dataset{
		Version: DatasetVersion, SourceVersion: report.Version,
		ScenarioSHA256: report.ScenarioSHA256, Currency: report.Currency,
		CampaignID: report.CampaignID, Config: cfg, Strategy: strategy,
		Rows: make([]DatasetRow, 0, cfg.Requests),
	}
	if report.Version == ContextVersion {
		dataset.Version = ContextDatasetVersion
	}
	for _, result := range report.Results {
		if result.Strategy != strategy {
			continue
		}
		for i, d := range result.Decisions {
			split := "test"
			if i < cfg.Requests*3/5 {
				split = "train"
			} else if i < cfg.Requests*4/5 {
				split = "validation"
			}
			row := DatasetRow{Context: d.Traffic.Context, RequestID: d.Traffic.RequestID, Split: split, FloorMicroCPM: d.Traffic.FloorMicroCPM}
			if d.Impression {
				row.Click = label(d.Click)
				row.ConversionGivenImpression = label(d.Conversion)
				if d.Click {
					row.ConversionGivenClick = label(d.Conversion)
				}
			}
			dataset.Rows = append(dataset.Rows, row)
		}
		return dataset, nil
	}
	return Dataset{}, fmt.Errorf("strategy absent from simulator report")
}
