// ad-predict runs a synthetic CPU benchmark or scores an offline model artifact.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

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
	mode := flags.String("mode", "report", "report, artifact or score (offline only)")
	path := flags.String("artifact", "", "canonical model JSON file")
	device := flags.String("device", "", "device")
	placement := flags.String("placement", "", "placement")
	category := flags.String("category", "", "category")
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
		if *path != "" || *device != "" || *placement != "" || *category != "" {
			return fail(fmt.Errorf("artifact path and context are only valid in score mode"))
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
	case "score":
		if *path == "" || *device == "" || *placement == "" || *category == "" {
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
