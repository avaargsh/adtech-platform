// Command openrtb-bench measures only the isolated synthetic auction fixture.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/internal/openrtbbench"
)

func main() {
	var c openrtbbench.Config
	flag.IntVar(&c.Requests, "requests", 1000, "measured attempts, 1..100000")
	flag.IntVar(&c.Warmup, "warmup", 100, "unmeasured attempts, 0..1000")
	flag.IntVar(&c.Workers, "workers", 8, "request workers, 1..64")
	flag.IntVar(&c.DSPs, "dsps", 3, "mock DSPs, 1..64")
	flag.IntVar(&c.Admission, "admission", 8, "concurrent admitted auctions, 1..64")
	flag.IntVar(&c.Slots, "slots", 24, "shared demand slots, 1..64")
	flag.IntVar(&c.TmaxMS, "tmax-ms", 1000, "request ceiling in milliseconds")
	flag.IntVar(&c.BidTimeoutMS, "bid-timeout-ms", 900, "engine timeout in milliseconds")
	flag.IntVar(&c.DelayMS, "delay-ms", 0, "synthetic delay per DSP in milliseconds")
	flag.IntVar(&c.DeadlineMS, "deadline-ms", 30000, "overall deadline in milliseconds")
	flag.BoolVar(&c.NoBid, "no-bid", false, "all DSPs return no-bid")
	artifact := flag.String("artifact", "", "local canonical RTB artifact for paired mode")
	bundle := flag.String("frozen-bundle", "", "local canonical frozen bundle for Platt/frozen comparison")
	pairs := flag.Int("pairs", 2, "alternating pairs (1..4) in model comparison mode")
	flag.Parse()
	if flag.NArg() != 0 || (*artifact != "" && *bundle != "") {
		fmt.Fprintln(os.Stderr, "unexpected arguments")
		os.Exit(2)
	}
	var report any
	var err error
	if *bundle != "" {
		var raw []byte
		raw, err = readBoundedFile(*bundle, predict.MaxFrozenRTBBundleBytes)
		if err == nil {
			report, err = openrtbbench.RunFrozenPaired(context.Background(), c, raw, *pairs)
		}
	} else if *artifact == "" {
		report, err = openrtbbench.Run(context.Background(), c)
	} else {
		var raw []byte
		raw, err = readArtifact(*artifact)
		if err == nil {
			report, err = openrtbbench.RunPaired(context.Background(), c, raw, *pairs)
		}
	}
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(report)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func readArtifact(path string) ([]byte, error) {
	return readBoundedFile(path, predict.MaxCalibratedArtifactBytes)
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid artifact file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}
