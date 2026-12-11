package predict

import (
	"fmt"
	"reflect"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const FrozenBudgetReplayVersion = "rtb-frozen-budget-replay/v1"

// FrozenBudgetReplay records offline evidence, not a live budget authority.
type FrozenBudgetReplay struct {
	Version           string                             `json:"version"`
	NonBillable       bool                               `json:"non_billable"`
	Config            simulator.Config                   `json:"config"`
	ModelSHA256       string                             `json:"model_sha256"`
	CalibrationSHA256 string                             `json:"calibration_sha256"`
	GateSHA256        string                             `json:"gate_sha256"`
	Method            CalibrationMethod                  `json:"method"`
	Decision          simulator.BudgetWeightedExperiment `json:"decision"`
}

// verifyFrozenBudgetSource regenerates observations, not model parameters.
// The calibration and training identities cover the actual used row slices;
// the selection scenario additionally binds the full source configuration.
func verifyFrozenBudgetSource(cfg simulator.Config, expected RTBDataSource, training bool, scenario *GateScenario) error {
	cfg.Seed = expected.Seed
	ds, err := simulator.BuildObservationDataset(cfg)
	if err != nil {
		return err
	}
	rows := ds.Rows
	if training {
		rows = rows[:cfg.Requests*3/5]
	}
	ctr, cvr, _, err := rtbExamples(rows)
	if err != nil {
		return err
	}
	actual, err := rtbDataSource(cfg.Seed, rows, ctr, cvr)
	if err != nil || actual != expected {
		return fmt.Errorf("frozen budget source rows mismatch")
	}
	if scenario != nil && !reflect.DeepEqual(gateScenario(ds), *scenario) {
		return fmt.Errorf("frozen budget selection scenario mismatch")
	}
	return nil
}

// RunFrozenRTBBudgetReplay validates the canonical bundle and matches its
// observation provenance to the supplied synthetic config. No response
// fitting or calibration selection occurs. Existing policy tuning is
// deterministic on its independent seed and frozen before holdout evaluation.
// The simulator retains the hard prefix cap and all settlement semantics.
func RunFrozenRTBBudgetReplay(cfg simulator.Config, raw []byte, policySeed, evaluationSeed uint64, stress bool) (FrozenBudgetReplay, error) {
	if cfg.ScenarioVersion != simulator.ContextVersion || cfg.Requests < 5 ||
		cfg.Requests > simulator.MaxRequests || cfg.BudgetNano <= 0 {
		return FrozenBudgetReplay{}, fmt.Errorf("invalid frozen budget replay config")
	}
	b, err := DecodeFrozenRTBBundle(raw)
	if err != nil {
		return FrozenBudgetReplay{}, err
	}
	if cfg.Seed != b.Artifact.Training.Seed || cfg.Requests*3/5 != b.Artifact.Training.Rows ||
		cfg.Requests != b.Artifact.Calibration.Rows {
		return FrozenBudgetReplay{}, fmt.Errorf("frozen budget training configuration mismatch")
	}
	seen := map[uint64]bool{cfg.Seed: true, b.Artifact.Calibration.Seed: true}
	for _, source := range b.Gate.SelectionSources {
		seen[source.Seed] = true
	}
	if seen[policySeed] || seen[evaluationSeed] || policySeed == evaluationSeed {
		return FrozenBudgetReplay{}, fmt.Errorf("overlapping frozen budget policy or evaluation seed")
	}
	if err := verifyFrozenBudgetSource(cfg, b.Artifact.Training, true, nil); err != nil {
		return FrozenBudgetReplay{}, err
	}
	if err := verifyFrozenBudgetSource(cfg, b.Artifact.Calibration, false, nil); err != nil {
		return FrozenBudgetReplay{}, err
	}
	for i, source := range b.Gate.SelectionSources {
		if err := verifyFrozenBudgetSource(cfg, source, false, &b.Gate.Selection[i].GateScenario); err != nil {
			return FrozenBudgetReplay{}, err
		}
	}
	scorer, err := NewFrozenRTBScorer(b)
	if err != nil {
		return FrozenBudgetReplay{}, err
	}
	score := func(f simulator.PrebidFeatures) (int64, int64, error) {
		p, err := scorer.Score(f)
		return p.CTRBPS, p.CVRBPS, err
	}
	run := simulator.RunBudgetFeedbackExperiment
	if stress {
		run = simulator.RunBudgetFeedbackStressExperiment
	}
	d, err := run(cfg, policySeed, evaluationSeed, score)
	if err != nil {
		return FrozenBudgetReplay{}, err
	}
	return FrozenBudgetReplay{
		Version: FrozenBudgetReplayVersion, NonBillable: true, Config: cfg,
		ModelSHA256: b.Artifact.ModelSHA256, CalibrationSHA256: b.Artifact.CalibrationSHA256,
		GateSHA256: b.Gate.SHA256, Method: b.Gate.Selected, Decision: d,
	}, nil
}
