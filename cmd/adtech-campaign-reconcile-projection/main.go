// adtech-campaign-reconcile-projection stages and confirms only an exact
// registered runtime projection. It never activates a runtime or projects an epoch.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/avaargsh/adtech-platform/internal/campaign"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

func run(ctx context.Context, args []string, dsns [5]string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("adtech-campaign-reconcile-projection", flag.ContinueOnError)
	fs.SetOutput(errOut)
	tenant := fs.String("tenant", "", "trusted tenant identity (required)")
	version := fs.String("version", "", "exact desired snapshot version (required)")
	runtime := fs.String("runtime-version", "", "exact registered runtime version (required)")
	generation := fs.Int64("generation", 0, "explicit desired generation (positive)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *tenant == "" || *version == "" || *runtime == "" || *generation <= 0 {
		fmt.Fprintln(errOut, "tenant, version, runtime version and positive generation required")
		return 2
	}
	for _, dsn := range dsns {
		if dsn == "" {
			fmt.Fprintln(errOut, "all five projection capabilities required")
			return 2
		}
	}
	var pools [5]*sql.DB
	for i, dsn := range dsns {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			fmt.Fprintln(errOut, "projection capability unavailable")
			return 1
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		pools[i] = db
	}
	// These constructors only require a non-nil pool. Use separate capabilities
	// and never construct a publisher, runtime writer, activator or epoch projector.
	reader, err := configsnapshot.NewRegistryReader(pools[0])
	if err != nil {
		return 1
	}
	registry, err := configsnapshot.NewRuntimeRegistryReader(pools[1])
	if err != nil {
		return 1
	}
	installer, err := configsnapshot.NewPolicyInstaller(pools[3])
	if err != nil {
		return 1
	}
	verifier, err := configsnapshot.NewPolicyVerifier(pools[4])
	if err != nil {
		return 1
	}
	reconciler, err := configsnapshot.NewProjectionReconciler(pools[2], reader, installer, verifier)
	if err != nil {
		return 1
	}
	receipt, err := campaign.ReconcileProjection(ctx, reconciler, registry, campaign.ProjectionRequest{
		TenantID: *tenant, Generation: *generation, SnapshotVersion: *version, RuntimeVersion: *runtime,
	})
	if err != nil {
		fmt.Fprintln(errOut, "projection reconciliation failed; inspect desired identity before retrying the exact target")
		return 1
	}
	if err := json.NewEncoder(out).Encode(receipt); err != nil {
		fmt.Fprintln(errOut, "write projection receipt failed; inspect desired identity before retrying the exact target")
		return 1
	}
	return 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], [5]string{
		os.Getenv("ADTECH_CONFIG_READER_DSN"),
		os.Getenv("ADTECH_RUNTIME_READER_DSN"),
		os.Getenv("ADTECH_PROJECTION_CONTROLLER_DSN"),
		os.Getenv("ADTECH_POLICY_INSTALLER_DSN"),
		os.Getenv("ADTECH_POLICY_VERIFIER_DSN"),
	}, os.Stdout, os.Stderr))
}
