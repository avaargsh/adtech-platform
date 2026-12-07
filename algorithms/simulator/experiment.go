package simulator

import (
	"fmt"
	"math"
)

const ExperimentVersion = "context-baseline/v1"
const minGroupObservations = 10

type LabelCounts struct {
	Observed int `json:"observed"`
	Positive int `json:"positive"`
}

func (c *LabelCounts) add(v bool) {
	c.Observed++
	if v {
		c.Positive++
	}
}

func (c LabelCounts) probability() float64 {
	return float64(c.Positive+1) / float64(c.Observed+2)
}

type LossMetrics struct {
	Brier   float64 `json:"brier"`
	LogLoss float64 `json:"log_loss"`
}

func (m *LossMetrics) add(p float64, v bool) {
	y := 0.0
	if v {
		y = 1
		m.LogLoss -= math.Log(p)
	} else {
		m.LogLoss -= math.Log1p(-p)
	}
	m.Brier += (p - y) * (p - y)
}

func (m *LossMetrics) average(n int) {
	m.Brier /= float64(n)
	m.LogLoss /= float64(n)
}

type GroupEvaluation struct {
	Context     ObservableContext `json:"context"`
	Train       LabelCounts       `json:"train"`
	Holdout     LabelCounts       `json:"holdout"`
	Probability float64           `json:"train_probability"`
}

type TargetEvaluation struct {
	Train               LabelCounts       `json:"train"`
	Holdout             LabelCounts       `json:"holdout"`
	ConstantProbability float64           `json:"constant_train_probability"`
	Constant            LossMetrics       `json:"constant"`
	Context             LossMetrics       `json:"context"`
	Groups              []GroupEvaluation `json:"groups"`
}

type ExperimentSource struct {
	Seed           uint64 `json:"seed"`
	ScenarioSHA256 string `json:"scenario_sha256"`
	Split          string `json:"split"`
	Rows           int    `json:"rows"`
}

type ContextExperiment struct {
	Version        string           `json:"version"`
	DatasetVersion string           `json:"dataset_version"`
	Config         Config           `json:"config"`
	Strategy       Strategy         `json:"strategy"`
	Train          ExperimentSource `json:"train"`
	Holdout        ExperimentSource `json:"holdout"`
	CTR            TargetEvaluation `json:"ctr"`
	CVR            TargetEvaluation `json:"cvr_given_click"`
}

// RunContextExperiment fits Laplace-smoothed empirical group rates on the
// training split of one seed, then scores all requests of an independent seed.
// Both baseline and group model use exactly the same observed labels. No
// validation/test labels from the training seed, oracle probabilities, market
// prices, request IDs or holdout outcomes participate in fitting.
func RunContextExperiment(cfg Config, holdoutSeed uint64) (ContextExperiment, error) {
	if cfg.ScenarioVersion != ContextVersion {
		return ContextExperiment{}, fmt.Errorf("context experiment requires %s", ContextVersion)
	}
	if cfg.Seed == holdoutSeed {
		return ContextExperiment{}, fmt.Errorf("holdout seed must differ from training seed")
	}
	train, err := BuildDataset(cfg, Fixed)
	if err != nil {
		return ContextExperiment{}, err
	}
	holdoutCfg := cfg
	holdoutCfg.Seed = holdoutSeed
	holdout, err := BuildDataset(holdoutCfg, Fixed)
	if err != nil {
		return ContextExperiment{}, err
	}
	if train.ScenarioSHA256 == holdout.ScenarioSHA256 {
		return ContextExperiment{}, fmt.Errorf("holdout scenario digest equals training scenario")
	}
	ctr, err := fitAndScore(train.Rows, holdout.Rows, func(r DatasetRow) *bool { return r.Click })
	if err != nil {
		return ContextExperiment{}, fmt.Errorf("CTR: %w", err)
	}
	cvr, err := fitAndScore(train.Rows, holdout.Rows, func(r DatasetRow) *bool { return r.ConversionGivenClick })
	if err != nil {
		return ContextExperiment{}, fmt.Errorf("conditional CVR: %w", err)
	}
	return ContextExperiment{
		Version: ExperimentVersion, DatasetVersion: train.Version, Config: cfg, Strategy: Fixed,
		Train:   ExperimentSource{Seed: cfg.Seed, ScenarioSHA256: train.ScenarioSHA256, Split: "train", Rows: cfg.Requests * 3 / 5},
		Holdout: ExperimentSource{Seed: holdoutSeed, ScenarioSHA256: holdout.ScenarioSHA256, Split: "all", Rows: cfg.Requests},
		CTR:     ctr, CVR: cvr,
	}, nil
}

func fitTarget(train []DatasetRow, target func(DatasetRow) *bool) (TargetEvaluation, error) {
	r := TargetEvaluation{Groups: make([]GroupEvaluation, 0, len(placements)*len(devices))}
	for _, p := range placements {
		for _, d := range devices {
			r.Groups = append(r.Groups, GroupEvaluation{Context: ObservableContext{Placement: p, Device: d}})
		}
	}
	for _, row := range train {
		if row.Split != "train" {
			continue
		}
		y := target(row)
		if y == nil {
			continue
		}
		i, err := observedGroup(row)
		if err != nil {
			return TargetEvaluation{}, err
		}
		r.Train.add(*y)
		r.Groups[i].Train.add(*y)
	}
	r.ConstantProbability = r.Train.probability()
	for i := range r.Groups {
		r.Groups[i].Probability = r.Groups[i].Train.probability()
	}
	if r.Train.Positive == 0 || r.Train.Positive == r.Train.Observed {
		return TargetEvaluation{}, fmt.Errorf("both observed label classes required in train")
	}
	for _, g := range r.Groups {
		if g.Train.Observed < minGroupObservations {
			return TargetEvaluation{}, fmt.Errorf("insufficient training observations for %s/%s (%d, minimum=%d)", g.Context.Placement, g.Context.Device, g.Train.Observed, minGroupObservations)
		}
	}
	return r, nil
}

func observedGroup(row DatasetRow) (int, error) {
	if row.Context == nil {
		return -1, fmt.Errorf("missing observable context")
	}
	i := row.Context.group()
	if i < 0 {
		return -1, fmt.Errorf("unknown observable context")
	}
	return i, nil
}
func fitAndScore(train, holdout []DatasetRow, target func(DatasetRow) *bool) (TargetEvaluation, error) {
	r, err := fitTarget(train, target)
	if err != nil {
		return TargetEvaluation{}, err
	}
	for _, row := range holdout {
		y := target(row)
		if y == nil {
			continue
		}
		i, err := observedGroup(row)
		if err != nil {
			return TargetEvaluation{}, err
		}
		r.Holdout.add(*y)
		r.Groups[i].Holdout.add(*y)
		r.Constant.add(r.ConstantProbability, *y)
		r.Context.add(r.Groups[i].Probability, *y)
	}
	if r.Holdout.Positive == 0 || r.Holdout.Positive == r.Holdout.Observed {
		return TargetEvaluation{}, fmt.Errorf("both observed label classes required in holdout")
	}
	for _, g := range r.Groups {
		if g.Holdout.Observed < minGroupObservations {
			return TargetEvaluation{}, fmt.Errorf("insufficient observations for %s/%s (train=%d holdout=%d, minimum=%d)", g.Context.Placement, g.Context.Device, g.Train.Observed, g.Holdout.Observed, minGroupObservations)
		}
	}
	r.Constant.average(r.Holdout.Observed)
	r.Context.average(r.Holdout.Observed)
	return r, nil
}
