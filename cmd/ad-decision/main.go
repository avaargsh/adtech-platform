// ad-decision ranks offline bid proposals from a calibrated model artifact.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

const maxRequestBytes = 1 << 20

type request struct {
	Candidates []addecision.Candidate `json:"candidates"`
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("ad-decision", flag.ContinueOnError)
	flags.SetOutput(stderr)
	artifactPath := flags.String("artifact", "", "calibrated model artifact JSON")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp { return 0 }
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, err); return 1 }
	if flags.NArg() != 0 || *artifactPath == "" {
		return fail(fmt.Errorf("artifact path is required and positional arguments are not accepted"))
	}
	artifactFile, err := os.Open(*artifactPath)
	if err != nil { return fail(err) }
	defer artifactFile.Close()
	artifactRaw, err := io.ReadAll(io.LimitReader(artifactFile, int64(predict.MaxCalibratedArtifactBytes)+1))
	if err != nil { return fail(err) }
	artifact, err := predict.DecodeCalibratedArtifact(artifactRaw)
	if err != nil { return fail(err) }

	input, err := io.ReadAll(io.LimitReader(stdin, maxRequestBytes+1))
	if err != nil { return fail(err) }
	if len(input) == 0 || len(input) > maxRequestBytes {
		return fail(fmt.Errorf("request must be between 1 byte and %d bytes", maxRequestBytes))
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	var req request
	if err := decoder.Decode(&req); err != nil { return fail(err) }
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fail(fmt.Errorf("request must contain exactly one JSON object"))
	}
	proposals, err := addecision.Rank(artifact, req.Candidates)
	if err != nil { return fail(err) }
	output, err := json.MarshalIndent(proposals, "", "  ")
	if err != nil { return fail(err) }
	output = append(output, '\n')
	if _, err := stdout.Write(output); err != nil { return fail(err) }
	return 0
}

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
