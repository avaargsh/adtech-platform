// Command openrtb-demo runs one local, non-billable synthetic auction.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/avaargsh/adtech-platform/internal/adapters/openrtb"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

const sample = `{"id":"auction-1","test":1,"at":1,"imp":[{"id":"imp-1","banner":{"w":300,"h":250},"bidfloor":1}],"tmax":500}`

func run(ctx context.Context, input io.Reader, output io.Writer) error {
	return runMode(ctx, input, output, false)
}

func runMode(ctx context.Context, input io.Reader, output io.Writer, trace bool) error {
	f, err := openrtbdemo.New(openrtbdemo.Config{
		Currency: "USD", Width: 300, Height: 250,
		MaxInFlight: 1, MaxConcurrentBids: 3,
		RequestCeiling: time.Second, BidTimeout: 200 * time.Millisecond,
		Scenarios: []openrtbdemo.Scenario{
			{AdapterID: "dsp-a", Seat: "seat-a", Quote: &demand.Quote{BidID: "bid-a", Currency: "USD", Price: 1500000}},
			{AdapterID: "dsp-b", Seat: "seat-b", Quote: &demand.Quote{BidID: "bid-b", Currency: "USD", Price: 2300000}},
			{AdapterID: "dsp-c", Seat: "seat-c"},
		},
	})
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(input, openrtb.MaxRequestBytes+1))
	if err != nil {
		return err
	}
	if trace {
		result, err := f.RunWithTrace(ctx, data)
		if err != nil { return err }
		return json.NewEncoder(output).Encode(result)
	}
	result, err := f.Run(ctx, data)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(result)
}

func main() {
	useSample := flag.Bool("sample", false, "run built-in synthetic request instead of reading stdin")
	trace := flag.Bool("trace", false, "include observed eligible bids and non-billable clearing evidence")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected arguments")
		os.Exit(2)
	}
	var input io.Reader = os.Stdin
	if *useSample {
		input = strings.NewReader(sample)
	}
	if err := runMode(context.Background(), input, os.Stdout, *trace); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
