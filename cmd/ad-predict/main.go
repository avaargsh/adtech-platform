// ad-predict runs synthetic CPU model benchmarks or scores an offline model artifact.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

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

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("ad-predict", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mode := flags.String("mode", "report", "report, artifact, benchmark or score (offline only)")
	path := flags.String("artifact", "", "canonical model JSON file")
	device := flags.String("device", "", "device")
	placement := flags.String("placement", "", "placement")
	category := flags.String("category", "", "category")
	holdoutSeeds := flags.String("holdout-seeds", "", "comma-separated independent test seeds (2-8)")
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
	case "report", "artifact":
		if *path != "" || *device != "" || *placement != "" || *category != "" || *holdoutSeeds != "" {
			return fail(fmt.Errorf("artifact path and scoring context are only valid in their respective modes"))
		}
		ds, err := contextdata.Generate(contextdata.DefaultConfig())
		if err != nil {
			return fail(err)
		}
		report, err := predict.Run(ds)
		if err != nil {
			return fail(err)
		}
		if *mode == "artifact" {
			a, err := predict.NewArtifact(report)
			if err != nil {
				return fail(err)
			}
			raw, err = predict.EncodeArtifact(a)
			if err != nil {
				return fail(err)
			}
		} else {
			raw, err = json.MarshalIndent(report, "", "  ")
			if err != nil {
				return fail(err)
			}
			raw = append(raw, '\n')
		}
	case "benchmark":
		if *path != "" || *device != "" || *placement != "" || *category != "" {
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
	case "score":
		if *holdoutSeeds != "" || *path == "" || *device == "" || *placement == "" || *category == "" {
			return fail(fmt.Errorf("score requires artifact, device, placement and category"))
		}
		a, err := loadArtifact(*path)
		if err != nil {
			return fail(err)
		}
		scores, err := a.Score(predict.Context{Device: *device, Placement: *placement, Category: *category})
		if err != nil {
			return fail(err)
		}
		raw, err = json.MarshalIndent(scores, "", "  ")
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
