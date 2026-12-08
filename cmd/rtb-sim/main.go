// rtb-sim emits a deterministic, synthetic paired-strategy report as JSON.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
	"github.com/avaargsh/adtech-platform/internal/auction"
)

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cfg := simulator.DefaultConfig()
	flags := flag.NewFlagSet("rtb-sim", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Uint64Var(&cfg.Seed, "seed", cfg.Seed, "deterministic traffic seed")
	flags.IntVar(&cfg.Requests, "requests", cfg.Requests, "number of synthetic requests")
	flags.Int64Var(&cfg.BudgetNano, "budget-nano", cfg.BudgetNano, "synthetic budget in nano currency units per strategy")
	fixed := flags.Int64("fixed-bid-micro-cpm", int64(cfg.FixedBidMicroCPM), "fixed bid in micro currency units per thousand impressions")
	flags.Int64Var(&cfg.ConversionValueNano, "conversion-value-nano", cfg.ConversionValueNano, "synthetic conversion value in nano currency units")
	flags.StringVar(&cfg.ScenarioVersion, "scenario-version", "", "scenario version (default rtb-sim/v1; opt-in rtb-sim/v2)")
	marketValidationSeed := flags.String("market-validation-seed", "", "select market quantile on a distinct validation seed")
	marketEvalSeed := flags.String("market-eval-seed", "", "evaluate the frozen market policy on a distinct holdout seed (v2 only)")

	budgetWeighted := flags.Bool("budget-weighted", false, "evaluate validation-selected shadow price and conditional market (v2 only)")
	budgetStress := flags.Bool("budget-stress", false, "evaluate frozen policies under synthetic market, composition and feedback-lag shocks (gated budget only)")
	calibratedDecision := flags.Bool("calibrated-decision", false, "evaluate calibrated RTB response and historical-market surplus policy (v2 only)")
	calibrationSelectionSeeds := flags.String("calibration-selection-seeds", "", "2–8 independent calibration selection seeds for gated decision or budget experiment")
	policyValidationSeed := flags.String("budget-policy-validation-seed", "", "independent policy tuning seed for gated budget experiment")
	marketSurplus := flags.Bool("market-surplus", false, "evaluate historical win probability and expected-surplus bidding (v2 only)")
	bidEvalSeed := flags.String("bid-eval-seed", "", "run learned bidding and prefix pacing on an independent seed (v2 only)")
	holdoutSeed := flags.String("holdout-seed", "", "fit context baseline and evaluate on independent seed (v2 only)")
	reportStdin := flags.Bool("report-stdin", false, "verify an existing paired report from stdin and export one dataset strategy")
	datasetStrategy := flags.String("dataset-strategy", "", "export one strategy dataset (fixed-v1 or expected-value-v1); empty emits paired report")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected positional arguments")
		return 2
	}
	cfg.FixedBidMicroCPM = auction.Price(*fixed)
	selectionSpecified, policySeedSpecified := false, false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "calibration-selection-seeds" {
			selectionSpecified = true
		}
		if f.Name == "budget-policy-validation-seed" {
			policySeedSpecified = true
		}
	})
	if selectionSpecified && ((!*calibratedDecision && !*budgetWeighted) || *calibrationSelectionSeeds == "") {
		fmt.Fprintln(stderr, "calibration-selection-seeds requires calibrated-decision or budget-weighted and a nonempty seed list")
		return 2
	}
	if policySeedSpecified != (*budgetWeighted && selectionSpecified) || (policySeedSpecified && *policyValidationSeed == "") {
		fmt.Fprintln(stderr, "gated budget-weighted requires a separate budget-policy-validation-seed")
		return 2
	}
	if *budgetStress && (!*budgetWeighted || !selectionSpecified || !policySeedSpecified) {
		fmt.Fprintln(stderr, "budget-stress requires gated budget-weighted mode")
		return 2
	}
	var report any
	var err error
	if *reportStdin {
		if *datasetStrategy != string(simulator.Fixed) && *datasetStrategy != string(simulator.ExpectedValue) {
			fmt.Fprintln(stderr, "report-stdin requires one supported dataset-strategy")
			return 2
		}
		conflict := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name != "report-stdin" && f.Name != "dataset-strategy" {
				conflict = true
			}
		})
		if conflict {
			fmt.Fprintln(stderr, "report-stdin cannot be combined with generator or holdout flags")
			return 2
		}
		var source simulator.Report
		source, err = simulator.DecodeReport(stdin)
		if err == nil {
			report, err = simulator.BuildDatasetFromReport(source, simulator.Strategy(*datasetStrategy))
		}
	} else if *marketValidationSeed != "" || *marketEvalSeed != "" || *marketSurplus || *calibratedDecision || *budgetWeighted {
		if (*marketSurplus && *calibratedDecision) || (*budgetWeighted && (*marketSurplus || *calibratedDecision)) || *marketValidationSeed == "" || *marketEvalSeed == "" || *bidEvalSeed != "" || *holdoutSeed != "" || *datasetStrategy != "" {
			fmt.Fprintln(stderr, "market experiment requires both seeds and excludes other experiment/export modes")
			return 2
		}
		validation, validationErr := strconv.ParseUint(*marketValidationSeed, 10, 64)
		evaluation, evaluationErr := strconv.ParseUint(*marketEvalSeed, 10, 64)
		if validationErr != nil || evaluationErr != nil {
			fmt.Fprintln(stderr, "invalid market validation or evaluation seed")
			return 2
		}

		if selectionSpecified {
			parts := strings.Split(*calibrationSelectionSeeds, ",")
			if len(parts) < 2 || len(parts) > 8 {
				fmt.Fprintln(stderr, "require 2 to 8 calibration selection seeds")
				return 2
			}
			seeds := make([]uint64, len(parts))
			for i, part := range parts {
				seeds[i], err = strconv.ParseUint(strings.TrimSpace(part), 10, 64)
				if err != nil {
					fmt.Fprintln(stderr, "invalid calibration selection seed")
					return 2
				}
			}
			if *budgetWeighted {
				policySeed, parseErr := strconv.ParseUint(*policyValidationSeed, 10, 64)
				if parseErr != nil {
					fmt.Fprintln(stderr, "invalid budget policy validation seed")
					return 2
				}
				if *budgetStress {
					report, err = predict.RunRTBGatedBudgetStressExperiment(cfg, validation, seeds, policySeed, evaluation)
				} else {
					report, err = predict.RunRTBGatedBudgetExperiment(cfg, validation, seeds, policySeed, evaluation)
				}
			} else {
				report, err = predict.RunRTBGatedDecisionExperiment(cfg, validation, seeds, evaluation)
			}
		} else if *budgetWeighted {
			report, err = predict.RunRTBBudgetExperiment(cfg, validation, evaluation)
		} else if *calibratedDecision {
			report, err = predict.RunRTBDecisionExperiment(cfg, validation, evaluation)
		} else if *marketSurplus {
			report, err = simulator.RunMarketSurplusExperiment(cfg, validation, evaluation)
		} else {
			report, err = simulator.RunMarketExperiment(cfg, validation, evaluation)
		}
	} else if *bidEvalSeed != "" {
		if *holdoutSeed != "" || *datasetStrategy != "" {
			fmt.Fprintln(stderr, "bid-eval-seed, holdout-seed and dataset-strategy are mutually exclusive")
			return 2
		}
		seed, parseErr := strconv.ParseUint(*bidEvalSeed, 10, 64)
		if parseErr != nil {
			fmt.Fprintln(stderr, "invalid bid evaluation seed")
			return 2
		}
		report, err = simulator.RunBidExperiment(cfg, seed)
	} else if *holdoutSeed != "" {
		if *datasetStrategy != "" {
			fmt.Fprintln(stderr, "holdout-seed and dataset-strategy are mutually exclusive")
			return 2
		}
		seed, parseErr := strconv.ParseUint(*holdoutSeed, 10, 64)
		if parseErr != nil {
			fmt.Fprintln(stderr, "invalid holdout seed")
			return 2
		}
		report, err = simulator.RunContextExperiment(cfg, seed)
	} else if *datasetStrategy == "" {
		report, err = simulator.Run(cfg)
	} else {
		report, err = simulator.BuildDataset(cfg, simulator.Strategy(*datasetStrategy))
	}
	if err == nil {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
