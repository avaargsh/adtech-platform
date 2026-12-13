// adtech-campaign-compile-runtime compiles a supported synthetic runtime
// offline. It does not register, publish, activate or serve anything.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/internal/campaign"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

func run(args []string, in io.Reader, out io.Writer) error {
	var d configsnapshot.RuntimeDraft
	fs := flag.NewFlagSet("adtech-campaign-compile-runtime", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&d.Endpoint, "endpoint", "", "canonical loopback DSP endpoint")
	fs.StringVar(&d.KeyID, "key-id", "", "producer key identifier, not secret material")
	fs.StringVar(&d.CredentialRevision, "credential-revision", "", "operator-provided credential revision")
	fs.IntVar(&d.Admission, "admission", 0, "admission limit")
	fs.IntVar(&d.Fanout, "fanout", 0, "fanout limit")
	fs.DurationVar(&d.DemandTimeout, "demand-timeout", 0, "demand timeout")
	fs.DurationVar(&d.DBTimeout, "db-timeout", 0, "database timeout")
	// Go's flag parser normally accepts repeated flags (last value wins).
	// Require exactly one occurrence of each supported named setting.
	if len(args) != 14 {
		return errors.New("require seven explicit flag/value pairs")
	}
	seen := make(map[string]bool, 7)
	for i := 0; i < len(args); i += 2 {
		name := args[i]
		if len(name) < 2 || name[0] != '-' || fs.Lookup(name[1:]) == nil || seen[name] {
			return errors.New("invalid or repeated runtime flag")
		}
		seen[name] = true
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New("invalid runtime flag values")
	}
	s, err := campaign.RestoreArtifactJSON(in)
	if err != nil {
		return errors.New("invalid compiled campaign artifact")
	}
	m, err := configsnapshot.CompileRuntime(s, d)
	if err != nil {
		return errors.New("unsupported synthetic runtime configuration")
	}
	result := struct {
		TenantID        string          `json:"tenant_id"`
		SnapshotVersion string          `json:"snapshot_version"`
		RuntimeVersion  string          `json:"runtime_version"`
		RuntimeManifest json.RawMessage `json:"runtime_manifest"`
	}{s.TenantID(), s.Version(), m.Version(), m.Canonical()}
	return json.NewEncoder(out).Encode(result)
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "campaign runtime compile:", err)
		os.Exit(1)
	}
}
