// rtb-dataset verifies a synthetic simulator report from stdin and emits one
// policy's observation dataset to stdout.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/algorithms/datasets"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("rtb-dataset", flag.ContinueOnError)
	flags.SetOutput(stderr)
	strategy := flags.String("strategy", "", "required: fixed-v1 or expected-value-v1")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || (*strategy != string(simulator.Fixed) && *strategy != string(simulator.ExpectedValue)) {
		fmt.Fprintln(stderr, "select exactly one supported -strategy; report is read from stdin")
		return 2
	}
	report, err := datasets.Decode(stdin)
	if err == nil {
		var dataset datasets.Dataset
		dataset, err = datasets.Build(report, simulator.Strategy(*strategy))
		if err == nil {
			encoder := json.NewEncoder(stdout)
			encoder.SetIndent("", "  ")
			err = encoder.Encode(dataset)
		}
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
