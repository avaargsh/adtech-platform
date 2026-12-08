// ad-predict runs synthetic CPU model benchmarks and offline scoring/proposals.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func parseHoldoutSeeds(raw string) ([]uint64, error) {
	parts := strings.Split(raw, ",")
	if len(parts) < 2 || len(parts) > 8 { return nil, fmt.Errorf("holdout seeds must contain 2 to 8 values") }
	out := make([]uint64, len(parts))
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" { return nil, fmt.Errorf("empty holdout seed") }
		seed, err := strconv.ParseUint(part, 10, 64)
		if err != nil { return nil, fmt.Errorf("invalid holdout seed %q", part) }
		out[i] = seed
	}
	return out, nil
}

func loadArtifact(path string) (predict.Artifact, error) {
	f, err := os.Open(path)
	if err != nil { return predict.Artifact{}, err }
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(predict.MaxArtifactBytes)+1))
	if err != nil { return predict.Artifact{}, err }
	return predict.DecodeArtifact(raw)
}

func loadCalibratedArtifact(path string) (predict.CalibratedArtifact, error) {
	f, err := os.Open(path)
	if err != nil { return predict.CalibratedArtifact{}, err }
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(predict.MaxCalibratedArtifactBytes)+1))
	if err != nil { return predict.CalibratedArtifact{}, err }
	return predict.DecodeCalibratedArtifact(raw)
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("ad-predict", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mode := flags.String("mode", "report", "report, artifact, calibrated-artifact, score, calibrated-score, propose, benchmark, rtb-report, rtb-benchmark or rtb-calibration-gate (offline only)")
	rtbSource := flags.String("rtb-source", "", "replay-verified rtb-sim/v2 paired report JSON file")
	rtbStrategy := flags.String("rtb-strategy", "", "one observed behavior strategy: fixed-v1 or expected-value-v1")
	path := flags.String("artifact", "", "canonical model JSON file")
	device := flags.String("device", "", "device")
	placement := flags.String("placement", "", "placement")
	category := flags.String("category", "", "category")
	candidateID := flags.String("candidate-id", "", "candidate identifier for propose mode")
	valueNano := flags.Int64("conversion-value-nano", 0, "conversion value in nano currency")
	maxBid := flags.Int64("max-bid-micro-cpm", 0, "campaign maximum bid in micro-CPM")
	remaining := flags.Int64("remaining-nano", -1, "remaining budget in nano currency")
	floor := flags.Int64("floor-micro-cpm", -1, "auction floor in micro-CPM")
	shading := flags.Int64("shading-bps", 10000, "expected-value shading in basis points")
	holdoutSeeds := flags.String("holdout-seeds", "", "comma-separated independent test seeds (2-8)")
	selectionSeeds := flags.String("selection-seeds", "", "independent calibration selection seeds (2-8), gate mode only")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp { return 0 }
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, err); return 1 }
	if flags.NArg() != 0 { return fail(fmt.Errorf("unexpected positional arguments")) }
	hasProposalArgs := *candidateID != "" || *valueNano != 0 || *maxBid != 0 || *remaining != -1 || *floor != -1 || *shading != 10000
	isRTB := *mode == "rtb-report" || *mode == "rtb-benchmark" || *mode == "rtb-calibration-gate"
	var invalidRTBFlags bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "mode":
		case "rtb-source", "rtb-strategy":
			invalidRTBFlags = invalidRTBFlags || !isRTB
		case "selection-seeds":
			invalidRTBFlags = invalidRTBFlags || *mode != "rtb-calibration-gate"
		case "holdout-seeds":
			invalidRTBFlags = invalidRTBFlags || *mode == "rtb-report"
		default:
			invalidRTBFlags = invalidRTBFlags || isRTB
		}
	})
	if invalidRTBFlags {
		return fail(fmt.Errorf("incompatible RTB benchmark/report flags"))
	}
	var raw []byte
	switch *mode {
	case "rtb-report", "rtb-benchmark", "rtb-calibration-gate":
		if *rtbSource == "" || *rtbStrategy == "" {
			return fail(fmt.Errorf("RTB modes require rtb-source and rtb-strategy"))
		}
		f, err := os.Open(*rtbSource)
		if err != nil {
			return fail(err)
		}
		defer f.Close()
		source, err := simulator.DecodeReport(f)
		if err != nil {
			return fail(err)
		}
		var report any
		strategy := simulator.Strategy(*rtbStrategy)
		if *mode == "rtb-calibration-gate" {
			selection, parseErr := parseHoldoutSeeds(*selectionSeeds)
			if parseErr != nil {
				return fail(fmt.Errorf("selection seeds: %w", parseErr))
			}
			evaluation, parseErr := parseHoldoutSeeds(*holdoutSeeds)
			if parseErr != nil {
				return fail(parseErr)
			}
			report, err = predict.RunRTBCalibrationGate(source, strategy, selection, evaluation)
		} else if *mode == "rtb-benchmark" {
			seeds, parseErr := parseHoldoutSeeds(*holdoutSeeds)
			if parseErr != nil {
				return fail(parseErr)
			}
			report, err = predict.BenchmarkRTB(source, strategy, seeds)
		} else {
			report, err = predict.RunRTB(source, strategy)
		}
		if err != nil {
			return fail(err)
		}
		raw, err = json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fail(err)
		}
		raw = append(raw, '\n')
	case "report", "artifact", "calibrated-artifact":
		if *path != "" || *device != "" || *placement != "" || *category != "" || *holdoutSeeds != "" || hasProposalArgs {
			return fail(fmt.Errorf("unexpected arguments for model generation mode"))
		}
		ds, err := contextdata.Generate(contextdata.DefaultConfig())
		if err != nil { return fail(err) }
		report, err := predict.Run(ds)
		if err != nil { return fail(err) }
		switch *mode {
		case "artifact":
			a, err := predict.NewArtifact(report)
			if err != nil { return fail(err) }
			raw, err = predict.EncodeArtifact(a)
		case "calibrated-artifact":
			calibration, err := predict.Calibrate(ds)
			if err != nil { return fail(err) }
			a, err := predict.NewCalibratedArtifact(report, calibration)
			if err != nil { return fail(err) }
			raw, err = predict.EncodeCalibratedArtifact(a)
		default:
			raw, err = json.MarshalIndent(report, "", "  ")
			if err == nil { raw = append(raw, '\n') }
		}
		if err != nil { return fail(err) }
	case "benchmark":
		if *path != "" || *device != "" || *placement != "" || *category != "" || hasProposalArgs {
			return fail(fmt.Errorf("unexpected arguments for benchmark mode"))
		}
		seedText := *holdoutSeeds
		if seedText == "" { seedText = "44,45,46" }
		seeds, err := parseHoldoutSeeds(seedText)
		if err != nil { return fail(err) }
		report, err := predict.Benchmark(contextdata.DefaultConfig(), seeds)
		if err != nil { return fail(err) }
		raw, err = json.MarshalIndent(report, "", "  ")
		if err != nil { return fail(err) }
		raw = append(raw, '\n')
	case "score", "calibrated-score":
		if *holdoutSeeds != "" || *path == "" || *device == "" || *placement == "" || *category == "" || hasProposalArgs {
			return fail(fmt.Errorf("score requires artifact, device, placement and category only"))
		}
		ctx := predict.Context{Device: *device, Placement: *placement, Category: *category}
		if *mode == "calibrated-score" {
			a, err := loadCalibratedArtifact(*path)
			if err != nil { return fail(err) }
			scores, err := a.Score(ctx)
			if err != nil { return fail(err) }
			raw, err = json.MarshalIndent(scores, "", "  ")
			if err != nil { return fail(err) }
		} else {
			a, err := loadArtifact(*path)
			if err != nil { return fail(err) }
			scores, err := a.Score(ctx)
			if err != nil { return fail(err) }
			raw, err = json.MarshalIndent(scores, "", "  ")
			if err != nil { return fail(err) }
		}
		raw = append(raw, '\n')
	case "propose":
		if *holdoutSeeds != "" || *path == "" || *device == "" || *placement == "" || *category == "" ||
			*candidateID == "" || *valueNano <= 0 || *maxBid <= 0 || *remaining < 0 || *floor < 0 {
			return fail(fmt.Errorf("propose requires calibrated artifact, candidate, context, value, caps, budget and floor"))
		}
		a, err := loadCalibratedArtifact(*path)
		if err != nil { return fail(err) }
		proposal, err := addecision.Propose(a, addecision.Candidate{
			ID: *candidateID,
			Context: predict.Context{Device: *device, Placement: *placement, Category: *category},
			ConversionValueNano: *valueNano, MaxBidMicroCPM: *maxBid,
			RemainingNano: *remaining, FloorMicroCPM: *floor, ShadingBPS: *shading,
		})
		if err != nil { return fail(err) }
		raw, err = json.MarshalIndent(proposal, "", "  ")
		if err != nil { return fail(err) }
		raw = append(raw, '\n')
	default:
		return fail(fmt.Errorf("unknown mode %q", *mode))
	}
	if _, err := stdout.Write(raw); err != nil { return fail(err) }
	return 0
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
