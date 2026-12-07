// ad-predict runs synthetic CPU model benchmarks or scores offline model artifacts.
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
)

func parseHoldoutSeeds(raw string) ([]uint64, error) {
	parts := strings.Split(raw, ",")
	if len(parts) < 2 || len(parts) > 8 {
		return nil, fmt.Errorf("holdout seeds must contain 2 to 8 values")
	}
	out := make([]uint64, len(parts))
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("empty holdout seed")
		}
		seed, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid holdout seed %q", part)
		}
		out[i] = seed
	}
	return out, nil
}

func loadArtifact(path string) (predict.Artifact, error) {
	f, err := os.Open(path)
	if err != nil {
		return predict.Artifact{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(predict.MaxArtifactBytes)+1))
	if err != nil {
		return predict.Artifact{}, err
	}
	return predict.DecodeArtifact(raw)
}

func loadCalibratedArtifact(path string) (predict.CalibratedArtifact, error) {
	f, err := os.Open(path)
	if err != nil {
		return predict.CalibratedArtifact{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(predict.MaxCalibratedArtifactBytes)+1))
	if err != nil {
		return predict.CalibratedArtifact{}, err
	}
	return predict.DecodeCalibratedArtifact(raw)
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("ad-predict", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mode := flags.String("mode", "report", "report, artifact, calibrated-artifact, score, calibrated-score, propose or benchmark (offline only)")
	path := flags.String("artifact", "", "canonical model JSON file")
	device := flags.String("device", "", "device")
	placement := flags.String("placement", "", "placement")
	category := flags.String("category", "", "category")
	holdoutSeeds := flags.String("holdout-seeds", "", "comma-separated independent test seeds (2-8)")
	candidateID := flags.String("candidate-id", "", "candidate identifier for offline proposal")
	conversionValue := flags.Int64("conversion-value-nano", 0, "value per conversion in nano currency units")
	maxBid := flags.Int64("max-bid-micro-cpm", 0, "maximum candidate bid in micro-CPM")
	remaining := flags.Int64("remaining-nano", -1, "remaining synthetic budget in nano currency units")
	floor := flags.Int64("floor-micro-cpm", -1, "minimum auction floor in micro-CPM")
	shading := flags.Int64("shading-bps", 10000, "expected-value bid discount in basis points [0,10000]")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if flags.NArg() != 0 {
		return fail(fmt.Errorf("unexpected positional arguments"))
	}
	var raw []byte
	switch *mode {
	case "report", "artifact", "calibrated-artifact":
		if *path != "" || *device != "" || *placement != "" || *category != "" || *holdoutSeeds != "" || *candidateID != "" || *conversionValue != 0 || *maxBid != 0 || *remaining != -1 || *floor != -1 || *shading != 10000 {
			return fail(fmt.Errorf("artifact path, scoring context and holdout seeds are not valid in this mode"))
		}
		ds, err := contextdata.Generate(contextdata.DefaultConfig())
		if err != nil {
			return fail(err)
		}
		report, err := predict.Run(ds)
		if err != nil {
			return fail(err)
		}
		switch *mode {
		case "artifact":
			a, err := predict.NewArtifact(report)
			if err != nil {
				return fail(err)
			}
			raw, err = predict.EncodeArtifact(a)
		case "calibrated-artifact":
			calibration, err := predict.Calibrate(ds)
			if err != nil {
				return fail(err)
			}
			a, err := predict.NewCalibratedArtifact(report, calibration)
			if err != nil {
				return fail(err)
			}
			raw, err = predict.EncodeCalibratedArtifact(a)
		default:
			raw, err = json.MarshalIndent(report, "", "  ")
			if err == nil {
				raw = append(raw, '\n')
			}
		}
		if err != nil {
			return fail(err)
		}
	case "benchmark":
		if *path != "" || *device != "" || *placement != "" || *category != "" || *candidateID != "" || *conversionValue != 0 || *maxBid != 0 || *remaining != -1 || *floor != -1 || *shading != 10000 {
			return fail(fmt.Errorf("artifact path and scoring context are not valid in benchmark mode"))
		}
		seedText := *holdoutSeeds
		if seedText == "" {
			seedText = "44,45,46"
		}
		seeds, err := parseHoldoutSeeds(seedText)
		if err != nil {
			return fail(err)
		}
		report, err := predict.Benchmark(contextdata.DefaultConfig(), seeds)
		if err != nil {
			return fail(err)
		}
		raw, err = json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fail(err)
		}
		raw = append(raw, '\n')
	case "propose":
		if *holdoutSeeds != "" || *path == "" || *candidateID == "" || *device == "" || *placement == "" || *category == "" ||
			*conversionValue <= 0 || *maxBid <= 0 || *remaining < 0 || *floor < 0 || *shading < 0 || *shading > 10000 {
			return fail(fmt.Errorf("propose requires a calibrated artifact, candidate ID, context, positive value and bid cap, non-negative budget/floor, and shading in [0,10000]"))
		}
		a, err := loadCalibratedArtifact(*path)
		if err != nil {
			return fail(err)
		}
		proposal, err := addecision.Propose(a, addecision.Candidate{
			ID: *candidateID,
			Context: predict.Context{Device: *device, Placement: *placement, Category: *category},
			ConversionValueNano: *conversionValue, MaxBidMicroCPM: *maxBid,
			RemainingNano: *remaining, FloorMicroCPM: *floor, ShadingBPS: *shading,
		})
		if err != nil {
			return fail(err)
		}
		raw, err = json.MarshalIndent(proposal, "", "  ")
		if err != nil {
			return fail(err)
		}
		raw = append(raw, '\n')
	case "score", "calibrated-score":
		if *holdoutSeeds != "" || *candidateID != "" || *conversionValue != 0 || *maxBid != 0 || *remaining != -1 || *floor != -1 || *shading != 10000 || *path == "" || *device == "" || *placement == "" || *category == "" {
			return fail(fmt.Errorf("score requires artifact, device, placement and category"))
		}
		ctx := predict.Context{Device: *device, Placement: *placement, Category: *category}
		if *mode == "calibrated-score" {
			a, err := loadCalibratedArtifact(*path)
			if err != nil {
				return fail(err)
			}
			scores, err := a.Score(ctx)
			if err != nil {
				return fail(err)
			}
			raw, err = json.MarshalIndent(scores, "", "  ")
		} else {
			a, err := loadArtifact(*path)
			if err != nil {
				return fail(err)
			}
			scores, err := a.Score(ctx)
			if err != nil {
				return fail(err)
			}
			raw, err = json.MarshalIndent(scores, "", "  ")
		}
		if err != nil {
			return fail(err)
		}
		raw = append(raw, '\n')
	default:
		return fail(fmt.Errorf("unknown mode %q", *mode))
	}
	if _, err := stdout.Write(raw); err != nil {
		return fail(err)
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
