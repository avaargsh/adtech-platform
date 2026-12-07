package simulator

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	BidExperimentVersion               = "model-bidding/v1"
	LearnedValue         Strategy      = "learned-value-v1"
	PacedValue           Strategy      = "learned-paced-v1"
	observationalBid     auction.Price = 900001
)

type BidModelGroup struct {
	Context ObservableContext `json:"context"`
	CTR     LabelCounts       `json:"ctr_train"`
	CVR     LabelCounts       `json:"conditional_cvr_train"`
	PCTRBPS int64             `json:"pctr_bps"`
	PCVRBPS int64             `json:"pcvr_bps"`
}

type BidModel struct {
	Version string          `json:"version"`
	Groups  []BidModelGroup `json:"groups"`
}

type BidExperiment struct {
	ExperimentVersion string           `json:"experiment_version"`
	TrainingConfig    Config           `json:"training_config"`
	Training          ExperimentSource `json:"training"`
	Model             BidModel         `json:"model"`
	Report
}

// Room under a linear request-count prefix cap, not wall-clock pacing.
// Quotient/remainder decomposition avoids overflowing an int64 budget.
func prefixBudget(budget int64, prefix, total int) int64 {
	n, k := int64(total), int64(prefix)
	return (budget/n)*k + (budget%n)*k/n
}

func bps(c LabelCounts) int64 {
	return int64(c.Positive+1) * probabilityScale / int64(c.Observed+2)
}

func fitBidModel(rows []DatasetRow) (BidModel, error) {
	ctr, err := fitTarget(rows, func(r DatasetRow) *bool { return r.Click })
	if err != nil {
		return BidModel{}, fmt.Errorf("CTR: %w", err)
	}
	cvr, err := fitTarget(rows, func(r DatasetRow) *bool { return r.ConversionGivenClick })
	if err != nil {
		return BidModel{}, fmt.Errorf("CVR: %w", err)
	}
	m := BidModel{Version: ExperimentVersion, Groups: make([]BidModelGroup, len(ctr.Groups))}
	for i, g := range ctr.Groups {
		c := cvr.Groups[i]
		m.Groups[i] = BidModelGroup{Context: g.Context, CTR: g.Train, CVR: c.Train, PCTRBPS: bps(g.Train), PCVRBPS: bps(c.Train)}
	}
	return m, nil
}

func (m BidModel) candidate(context *ObservableContext, value int64) (auction.Price, error) {
	if context == nil {
		return 0, fmt.Errorf("missing context")
	}
	i := context.group()
	if i < 0 || i >= len(m.Groups) || m.Groups[i].Context != *context {
		return 0, fmt.Errorf("unsupported context")
	}
	g := m.Groups[i]
	return expectedValueBid(value, g.PCTRBPS, g.PCVRBPS), nil
}

func evaluateModel(cfg Config, strategy Strategy, scenario []fixture, model BidModel, paced bool) (Result, error) {
	return evaluatePolicy(cfg, strategy, scenario, func(input Traffic) (auction.Price, error) {
		// Only the observed context reaches the learned model.
		return model.candidate(input.Context, cfg.ConversionValueNano)
	}, paced)
}

// RunBidExperiment trains on a distinct seed with a deliberately fully
// observed synthetic behavior policy and freezes the model before generating
// the common evaluation scenario. The four policies have independent equal
// budget caps and reuse the existing first-price clearing and billing fixture.
func RunBidExperiment(cfg Config, evaluationSeed uint64) (BidExperiment, error) {
	if err := cfg.validate(); err != nil {
		return BidExperiment{}, err
	}
	if cfg.ScenarioVersion != ContextVersion {
		return BidExperiment{}, fmt.Errorf("bid experiment requires %s", ContextVersion)
	}
	if cfg.Seed == evaluationSeed {
		return BidExperiment{}, fmt.Errorf("evaluation seed must differ from training seed")
	}
	trainCfg, ds, model, err := prepareBidTraining(cfg)
	if err != nil {
		return BidExperiment{}, err
	}
	evalCfg := cfg
	evalCfg.Seed = evaluationSeed
	scenario, version, digest, err := scenarioForConfig(evalCfg)
	if err != nil {
		return BidExperiment{}, err
	}
	if ds.ScenarioSHA256 == digest {
		return BidExperiment{}, fmt.Errorf("training and evaluation scenario digests match")
	}
	r := BidExperiment{ExperimentVersion: BidExperimentVersion, TrainingConfig: trainCfg,
		Training: ExperimentSource{Seed: cfg.Seed, ScenarioSHA256: ds.ScenarioSHA256, Split: "train", Rows: cfg.Requests * 3 / 5},
		Model:    model, Report: Report{Version: version, Currency: "CNY", CampaignID: CampaignID, Config: evalCfg, ScenarioSHA256: digest}}
	for _, strategy := range []Strategy{Fixed, ExpectedValue, LearnedValue, PacedValue} {
		var result Result
		if strategy == Fixed || strategy == ExpectedValue {
			result, err = evaluate(evalCfg, strategy, scenario)
		} else {
			result, err = evaluateModel(evalCfg, strategy, scenario, model, strategy == PacedValue)
		}
		if err != nil {
			return BidExperiment{}, err
		}
		r.Results = append(r.Results, result)
	}
	return r, nil
}

// prepareBidTraining is the shared observed-label model fitting path.
func prepareBidTraining(cfg Config) (Config, Dataset, BidModel, error) {
	ds, err := BuildObservationDataset(cfg)
	if err != nil {
		return Config{}, Dataset{}, BidModel{}, err
	}
	trainCfg := ds.Config
	model, err := fitBidModel(ds.Rows)
	if err != nil {
		return Config{}, Dataset{}, BidModel{}, err
	}
	return trainCfg, ds, model, nil
}

// BuildObservationDataset uses the shared deliberately fully observed synthetic
// behavior policy. It does not grant access to production or counterfactual labels.
func BuildObservationDataset(cfg Config) (Dataset, error) {
	if err := cfg.validate(); err != nil {
		return Dataset{}, err
	}
	if cfg.ScenarioVersion != ContextVersion {
		return Dataset{}, fmt.Errorf("observation dataset requires %s", ContextVersion)
	}
	trainCfg := cfg
	trainCfg.FixedBidMicroCPM = observationalBid
	trainCfg.BudgetNano = int64(observationalBid) * int64(trainCfg.Requests)
	ds, err := BuildDataset(trainCfg, Fixed)
	if err != nil {
		return Dataset{}, err
	}
	// The training behavior must cover every request. A changed generator
	// must not silently turn this benchmark into censored training.
	for _, row := range ds.Rows {
		if row.Click == nil {
			return Dataset{}, fmt.Errorf("training behavior did not cover %s", row.RequestID)
		}
	}
	return ds, nil
}
