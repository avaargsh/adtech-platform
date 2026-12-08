package predict

import (
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const RTBBudgetExperimentVersion = "rtb-calibrated-budget/v1"

type RTBBudgetExperiment struct {
	Version  string                             `json:"version"`
	Artifact RTBCalibratedArtifact              `json:"artifact"`
	Decision simulator.BudgetWeightedExperiment `json:"decision"`
}

// calibratedScorer is shared by both decision experiments.
func calibratedScorer(a RTBCalibratedArtifact) simulator.ResponseScorer {
	return func(f simulator.PrebidFeatures) (int64, int64, error) {
		s, err := a.Score(f)
		if err != nil {
			return 0, 0, err
		}
		return int64(math.Floor(s.CalibratedCTR * 10000)), int64(math.Floor(s.CalibratedCVR * 10000)), nil
	}
}

func RunRTBBudgetExperiment(cfg simulator.Config, validationSeed, evaluationSeed uint64) (RTBBudgetExperiment, error) {
	if cfg.Seed == validationSeed || cfg.Seed == evaluationSeed || validationSeed == evaluationSeed {
		return RTBBudgetExperiment{}, fmt.Errorf("RTB budget seeds must be distinct")
	}
	a, err := FitRTBCalibratedArtifact(cfg, validationSeed)
	if err != nil {
		return RTBBudgetExperiment{}, err
	}
	result, err := simulator.RunBudgetWeightedExperiment(cfg, validationSeed, evaluationSeed, calibratedScorer(a))
	if err != nil {
		return RTBBudgetExperiment{}, err
	}
	return RTBBudgetExperiment{Version: RTBBudgetExperimentVersion, Artifact: a, Decision: result}, nil
}

const RTBGatedBudgetVersion = "rtb-gated-budget/v1"

type RTBGatedBudgetExperiment struct {
	Version  string                             `json:"version"`
	Artifact RTBCalibratedArtifact              `json:"artifact"`
	Gate     RTBDecisionGate                    `json:"gate"`
	Decision simulator.BudgetWeightedExperiment `json:"decision"`
}

// RunRTBGatedBudgetExperiment freezes the model and gate before independent
// policy tuning. The selected policy never observes evaluation outcomes.
func RunRTBGatedBudgetExperiment(cfg simulator.Config, calibrationSeed uint64, selection []uint64, policySeed, evaluationSeed uint64) (RTBGatedBudgetExperiment, error) {
	return runRTBGatedBudgetExperiment(cfg, calibrationSeed, selection, policySeed, evaluationSeed, false)
}

// RunRTBGatedBudgetStressExperiment keeps the gate and policy selection
// unchanged and runs the stress suite only against frozen held-out policies.
func RunRTBGatedBudgetStressExperiment(cfg simulator.Config, calibrationSeed uint64, selection []uint64, policySeed, evaluationSeed uint64) (RTBGatedBudgetExperiment, error) {
	return runRTBGatedBudgetExperiment(cfg, calibrationSeed, selection, policySeed, evaluationSeed, true)
}

func runRTBGatedBudgetExperiment(cfg simulator.Config, calibrationSeed uint64, selection []uint64, policySeed, evaluationSeed uint64, stress bool) (RTBGatedBudgetExperiment, error) {
	if err := gatedDecisionSeeds(cfg.Seed, calibrationSeed, evaluationSeed, selection); err != nil {
		return RTBGatedBudgetExperiment{}, err
	}
	if err := gatedDecisionSeeds(cfg.Seed, calibrationSeed, policySeed, selection); err != nil || policySeed == evaluationSeed {
		return RTBGatedBudgetExperiment{}, fmt.Errorf("budget policy seed must be independent of fitting, gate selection and evaluation")
	}
	a, err := FitRTBCalibratedArtifact(cfg, calibrationSeed)
	if err != nil {
		return RTBGatedBudgetExperiment{}, err
	}
	gate, err := fitDecisionGate(cfg, a, selection)
	if err != nil {
		return RTBGatedBudgetExperiment{}, err
	}
	score, err := gate.scorer(a)
	if err != nil {
		return RTBGatedBudgetExperiment{}, err
	}
	run := simulator.RunBudgetFeedbackExperiment
	if stress {
		run = simulator.RunBudgetFeedbackStressExperiment
	}
	result, err := run(cfg, policySeed, evaluationSeed, score)
	if err != nil {
		return RTBGatedBudgetExperiment{}, err
	}
	return RTBGatedBudgetExperiment{Version: RTBGatedBudgetVersion, Artifact: a, Gate: gate, Decision: result}, nil
}
