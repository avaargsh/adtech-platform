package predict

import (
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

const RTBDecisionExperimentVersion = "rtb-calibrated-decision/v1"

type RTBResponseEvaluation struct {
	Raw        Metrics `json:"raw"`
	Calibrated Metrics `json:"calibrated"`
}

type RTBDecisionExperiment struct {
	Version  string                            `json:"version"`
	Artifact RTBCalibratedArtifact             `json:"artifact"`
	Holdout  RTBDataSource                     `json:"response_holdout"`
	CTR      RTBResponseEvaluation             `json:"ctr"`
	CVR      RTBResponseEvaluation             `json:"conditional_cvr"`
	Joint    RTBResponseEvaluation             `json:"joint_conversion"`
	Market   simulator.MarketSurplusExperiment `json:"market"`
}

// RunRTBDecisionExperiment freezes the RTB response artifact before scoring
// any evaluation traffic. Response metrics use the fully observed synthetic
// behavior policy while financial metrics use independent paced bid policies.
func RunRTBDecisionExperiment(cfg simulator.Config, validationSeed, evaluationSeed uint64) (RTBDecisionExperiment, error) {
	if cfg.Seed == validationSeed || cfg.Seed == evaluationSeed || validationSeed == evaluationSeed {
		return RTBDecisionExperiment{}, fmt.Errorf("RTB decision seeds must be distinct")
	}
	a, err := FitRTBCalibratedArtifact(cfg, validationSeed)
	if err != nil {
		return RTBDecisionExperiment{}, err
	}
	holdoutCfg := cfg
	holdoutCfg.Seed = evaluationSeed
	holdout, err := simulator.BuildObservationDataset(holdoutCfg)
	if err != nil {
		return RTBDecisionExperiment{}, err
	}
	out, err := evaluateRTBResponse(a, holdout)
	if err != nil {
		return RTBDecisionExperiment{}, err
	}
	out.Market, err = simulator.RunScoredMarketSurplusExperiment(cfg, validationSeed, evaluationSeed, func(f simulator.PrebidFeatures) (int64, int64, error) {
		s, err := a.Score(f)
		if err != nil {
			return 0, 0, err
		}
		// Match the existing conservative BPS quantization and bounded
		// integer expected-value path, never round a bid upward.
		return int64(math.Floor(s.CalibratedCTR * 10000)), int64(math.Floor(s.CalibratedCVR * 10000)), nil
	})
	if err != nil {
		return RTBDecisionExperiment{}, err
	}
	return out, nil
}

func evaluateRTBResponse(a RTBCalibratedArtifact, ds simulator.Dataset) (RTBDecisionExperiment, error) {
	if err := a.validate(); err != nil {
		return RTBDecisionExperiment{}, err
	}
	if ds.Config.Seed == a.Training.Seed || ds.Config.Seed == a.Calibration.Seed {
		return RTBDecisionExperiment{}, fmt.Errorf("RTB response holdout overlaps fitting seeds")
	}
	ctr, cvr, joint, err := rtbExamples(ds.Rows)
	if err != nil {
		return RTBDecisionExperiment{}, err
	}
	source, err := rtbDataSource(ds.Config.Seed, ds.Rows, ctr, cvr)
	if err != nil {
		return RTBDecisionExperiment{}, err
	}
	if source.SHA256 == a.Training.SHA256 || source.SHA256 == a.Calibration.SHA256 {
		return RTBDecisionExperiment{}, fmt.Errorf("RTB holdout digest overlaps fitting data")
	}
	out := RTBDecisionExperiment{Version: RTBDecisionExperimentVersion, Artifact: a, Holdout: source}
	for i, es := range [][]example{ctr, cvr, joint} {
		p, q, y := make([]float64, len(es)), make([]float64, len(es)), make([]bool, len(es))
		for j, e := range es {
			s := a.scoreFeatures(e.x)
			switch i {
			case 0:
				p[j], q[j] = s.CTR, s.CalibratedCTR
			case 1:
				p[j], q[j] = s.CVR, s.CalibratedCVR
			case 2:
				p[j], q[j] = s.Joint, s.CalibratedJoint
			}
			y[j] = e.y
		}
		task := []*RTBResponseEvaluation{&out.CTR, &out.CVR, &out.Joint}[i]
		task.Raw, err = metrics(p, y)
		if err != nil {
			return RTBDecisionExperiment{}, err
		}
		task.Calibrated, err = metrics(q, y)
		if err != nil {
			return RTBDecisionExperiment{}, err
		}
	}
	return out, nil
}
