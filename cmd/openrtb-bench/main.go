// Command openrtb-bench measures only the isolated synthetic auction fixture.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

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
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected arguments")
		os.Exit(2)
	}
	r, err := openrtbbench.Run(context.Background(), c)
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(r)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
