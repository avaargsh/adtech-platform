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
