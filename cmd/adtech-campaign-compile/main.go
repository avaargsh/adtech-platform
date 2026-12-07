// adtech-campaign-compile is an offline authoring tool; it never connects to
// PostgreSQL, publishes configuration, activates a worker or changes money.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/avaargsh/adtech-platform/internal/campaign"
)

func run(in io.Reader, out io.Writer) error {
	snapshot, err := campaign.CompileJSON(in)
	if err != nil {
		return err
	}
	result := struct {
		TenantID string          `json:"tenant_id"`
		Version  string          `json:"snapshot_version"`
		Snapshot json.RawMessage `json:"snapshot"`
	}{snapshot.TenantID(), snapshot.Version(), snapshot.Canonical()}
	return json.NewEncoder(out).Encode(result)
}

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: adtech-campaign-compile < campaign-draft.json")
		os.Exit(2)
	}
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "campaign compile:", err)
		os.Exit(1)
	}
}
