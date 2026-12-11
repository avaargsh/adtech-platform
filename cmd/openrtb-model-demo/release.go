package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func readReleaseFile(path string, limit int64) ([]byte, error) {
	if path == "" {
		return nil, errors.New("release input path required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return nil, errors.New("invalid release input file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return nil, errors.New("invalid opened release input")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || int64(len(raw)) > limit {
		return nil, errors.New("invalid release input size")
	}
	return raw, nil
}

// runFrozenRelease emits only canonical manifest bytes on successful
// verification. HOLD is valid evidence, never serving authorization.
func runFrozenRelease(ctx context.Context, command string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	artifact := fs.String("artifact", "", "local frozen model bundle")
	evidence := fs.String("evidence", "", "complete frozen budget stress report")
	version := fs.String("policy", "", "explicit offline review policy version")
	policySeed := fs.Uint64("policy-seed", 0, "independent policy-selection seed")
	evaluationSeed := fs.Uint64("evaluation-seed", 0, "independent evaluation seed")
	manifest := fs.String("manifest", "", "canonical manifest to verify")
	expected := fs.String("expected-id", "", "independently supplied manifest SHA-256")
	if err := fs.Parse(args); err != nil {
		return err
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if fs.NArg() != 0 || *artifact == "" || *evidence == "" ||
		*version != predict.FrozenReleasePolicyVersion ||
		!seen["policy-seed"] || !seen["evaluation-seed"] {
		return errors.New("invalid release arguments or missing explicit policy")
	}
	switch command {
	case "release-compile":
		if seen["manifest"] || seen["expected-id"] {
			return errors.New("restore arguments not allowed for compile")
		}
	case "release-verify":
		if *manifest == "" || len(*expected) != 64 {
			return errors.New("manifest and independent expected identity required")
		}
	default:
		return errors.New("unknown release command")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	bundle, err := readReleaseFile(*artifact, predict.MaxFrozenRTBBundleBytes)
	if err != nil {
		return err
	}
	report, err := readReleaseFile(*evidence, predict.MaxFrozenReleaseEvidenceBytes)
	if err != nil {
		return err
	}
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.Seed = 42
	cfg.BudgetNano = 3_000_000_000
	policy := predict.FrozenReleasePolicy{
		Version: *version, Config: cfg, PolicySeed: *policySeed, EvaluationSeed: *evaluationSeed,
	}
	var m predict.FrozenModelRelease
	if command == "release-compile" {
		m, err = predict.CompileFrozenModelRelease(bundle, report, policy)
	} else {
		var raw []byte
		raw, err = readReleaseFile(*manifest, predict.MaxFrozenReleaseManifestBytes)
		if err == nil {
			m, err = predict.RestoreFrozenModelRelease(*expected, raw, bundle, report, policy)
		}
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	n, err := out.Write(raw)
	if err == nil && n != len(raw) {
		return io.ErrShortWrite
	}
	return err
}
