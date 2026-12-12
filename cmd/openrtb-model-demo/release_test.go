package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func TestFrozenReleaseCommand(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var out bytes.Buffer
	if err := run(ctx, []string{"export-frozen"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	bundle := write("bundle.json", out.Bytes())
	out.Reset()
	if err := run(ctx, []string{"budget-frozen", "-artifact", bundle, "-stress"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	evidence := write("evidence.json", out.Bytes())
	common := []string{"-artifact", bundle, "-evidence", evidence, "-policy", predict.FrozenReleasePolicyVersion, "-policy-seed", "703", "-evaluation-seed", "801"}
	invoke := func(command string, extra ...string) ([]byte, error) {
		out.Reset()
		args := append([]string{command}, common...)
		args = append(args, extra...)
		err := run(ctx, args, nil, &out)
		return bytes.Clone(out.Bytes()), err
	}
	raw, err := invoke("release-compile")
	if err != nil {
		t.Fatal(err)
	}
	var m predict.FrozenModelRelease
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != predict.FrozenModelReleaseVersion || m.Status != "HOLD" || !m.NonBillable || len(m.Checks) != 6 {
		t.Fatal("unexpected release manifest")
	}
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(raw, canonical) {
		t.Fatal("manifest must be exact canonical bytes", err)
	}
	manifest := write("manifest.json", raw)
	verified, err := invoke("release-verify", "-manifest", manifest, "-expected-id", m.Identity())
	if err != nil || !bytes.Equal(raw, verified) {
		t.Fatal("exact restore failed", err)
	}
	for _, args := range [][]string{
		{"release-verify"},
		{"release-verify", "-manifest", manifest, "-expected-id", "wrong"},
		{"release-compile", "-manifest", manifest},
		{"release-compile", "-policy", "unsupported"},
		{"release-compile", "-evaluation-seed", "703"},
		{"release-compile", "-evidence", write("broken.json", []byte("{}"))},
		{"release-compile", "-artifact", dir},
		{"release-compile", "extra"},
	} {
		raw, err := invoke(args[0], args[1:]...)
		if err == nil || len(raw) != 0 {
			t.Fatal("accepted invalid invocation", args, err)
		}
	}
	for _, args := range [][]string{
		{"release-compile", "-artifact", bundle, "-evidence", evidence},
		{"release-compile", "-artifact", bundle, "-evidence", evidence, "-policy", predict.FrozenReleasePolicyVersion, "-policy-seed", "703"},
	} {
		out.Reset()
		if err := run(ctx, args, nil, &out); err == nil || out.Len() != 0 {
			t.Fatal("missing explicit policy accepted")
		}
	}
}
