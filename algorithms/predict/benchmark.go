package predict

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

const BenchmarkVersion = "ad-frozen-holdouts/v1"

type HoldoutReport struct {
	Seed uint64          `json:"seed"`
	CTR  CalibrationTask `json:"ctr"`
	CVR  CalibrationTask `json:"conditional_cvr"`
}

type BenchmarkReport struct {
	Version  string          `json:"version"`
	Artifact Artifact        `json:"artifact"`
	Holdouts []HoldoutReport `json:"holdouts"`
}

// Benchmark freezes LR weights after training and Platt parameters after
// validation, then scores 2–8 distinct synthetic holdout streams.
// Every holdout is reported in caller-supplied order; no best-seed selection.
func Benchmark(cfg contextdata.Config, seeds []uint64) (BenchmarkReport, error) {
	if len(seeds) < 2 || len(seeds) > 8 {
		return BenchmarkReport{}, fmt.Errorf("require 2 to 8 holdout seeds")
	}
	seen := map[uint64]bool{cfg.TrainSeed: true, cfg.ValidationSeed: true}
	for _, seed := range seeds {
		if seen[seed] {
			return BenchmarkReport{}, fmt.Errorf("duplicate or fitting seed in holdouts")
		}
		seen[seed] = true
	}
	ds, err := contextdata.Generate(cfg)
	if err != nil {
		return BenchmarkReport{}, err
	}
	if err := contextdata.Validate(ds); err != nil {
		return BenchmarkReport{}, err
	}
	r := Report{Version: Version, Config: cfg}
	models := []*Model{&r.CTR.Model, &r.CVR.Model}
	var parameters [2]Platt
	var counts [2]int
	for i, model := range models {
		cvr := i == 1
		*model, err = fit(ds.Splits[0].Rows, cvr)
		if err != nil {
			return BenchmarkReport{}, err
		}
		p, y, err := predictions(*model, ds.Splits[1].Rows, cvr)
		if err != nil {
			return BenchmarkReport{}, err
		}
		parameters[i], err = fitPlatt(p, y)
		if err != nil {
			return BenchmarkReport{}, err
		}
		counts[i] = len(p)
	}
	artifact, err := NewArtifact(r)
	if err != nil {
		return BenchmarkReport{}, err
	}
	out := BenchmarkReport{Version: BenchmarkVersion, Artifact: artifact}
	for _, seed := range seeds {
		holdoutCfg := cfg
		holdoutCfg.TestSeed = seed
		// Independent generator streams; only test rows enter evaluation.
		holdout, err := contextdata.Generate(holdoutCfg)
		if err != nil {
			return BenchmarkReport{}, err
		}
		if err := contextdata.Validate(holdout); err != nil {
			return BenchmarkReport{}, err
		}
		item := HoldoutReport{Seed: seed}
		for i, task := range []*CalibrationTask{&item.CTR, &item.CVR} {
			p, y, err := predictions(*models[i], holdout.Splits[2].Rows, i == 1)
			if err != nil {
				return BenchmarkReport{}, err
			}
			task.Parameters, task.CalibrationN = parameters[i], counts[i]
			q := make([]float64, len(p))
			for j, v := range p {
				q[j] = parameters[i].apply(v)
			}
			if task.Raw, err = metrics(p, y); err != nil {
				return BenchmarkReport{}, err
			}
			if task.Calibrated, err = metrics(q, y); err != nil {
				return BenchmarkReport{}, err
			}
		}
		out.Holdouts = append(out.Holdouts, item)
	}
	return out, nil
}
