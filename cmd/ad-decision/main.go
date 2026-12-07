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


// All request JSON field names are ASCII lower snake_case. Reject aliases
// before encoding/json can match them case-insensitively.
func rejectAmbiguousJSONKeys(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value func() error
	value = func() error {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := make(map[string]struct{})
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok {
					return fmt.Errorf("JSON object key is not a string")
				}
				for _, c := range key {
					if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
						return fmt.Errorf("noncanonical JSON object key %q", key)
					}
				}
				if _, exists := seen[key]; exists {
					return fmt.Errorf("duplicate JSON object key %q", key)
				}
				seen[key] = struct{}{}
				if err := value(); err != nil {
					return err
				}
			}
			end, err := decoder.Token()
			if err != nil {
				return err
			}
			if end != json.Delim('}') {
				return fmt.Errorf("unterminated JSON object")
			}
		case '[':
			for decoder.More() {
				if err := value(); err != nil {
					return err
				}
			}
			end, err := decoder.Token()
			if err != nil {
				return err
			}
			if end != json.Delim(']') {
				return fmt.Errorf("unterminated JSON array")
			}
		default:
			return fmt.Errorf("unexpected JSON delimiter %q", delim)
		}
		return nil
	}
	if err := value(); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("request must contain exactly one JSON value")
	}
	return nil
}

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
	if err := rejectAmbiguousJSONKeys(input); err != nil {
		return fail(err)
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
