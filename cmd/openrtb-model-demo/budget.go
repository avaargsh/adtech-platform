package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func runFrozenBudget(ctx context.Context, args []string, input io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("budget-frozen", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("artifact", "", "local canonical frozen bundle")
	policy := fs.Uint64("policy-seed", 703, "independent policy-selection seed")
	evaluation := fs.Uint64("evaluation-seed", 801, "independent holdout seed")
	stress := fs.Bool("stress", false, "run existing held-out stress suite")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected budget replay arguments")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if *path != "" {
		info, err := os.Stat(*path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > predict.MaxFrozenRTBBundleBytes {
			return errors.New("invalid frozen bundle file")
		}
		f, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer f.Close()
		input = f
	}
	if input == nil {
		return errors.New("artifact path is required")
	}
	raw, err := io.ReadAll(io.LimitReader(input, predict.MaxFrozenRTBBundleBytes+1))
	if err != nil {
		return err
	}
	// Explicitly reproduce the export-frozen source configuration.
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.Seed = 42
	cfg.BudgetNano = 3_000_000_000
	r, err := predict.RunFrozenRTBBudgetReplay(cfg, raw, *policy, *evaluation, *stress)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(r)
}
