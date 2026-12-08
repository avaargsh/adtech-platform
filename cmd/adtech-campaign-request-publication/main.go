// adtech-campaign-request-publication records only a desired publication intent
// for an exact registered Campaign snapshot. It never activates a runtime.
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

func run(ctx context.Context, args []string, readerDSN, publisherDSN string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("adtech-campaign-request-publication", flag.ContinueOnError)
	fs.SetOutput(errOut)
	tenant := fs.String("tenant", "", "trusted tenant identity (required)")
	version := fs.String("version", "", "exact registered snapshot version (required)")
	op := fs.String("operation", "", "stable operation identity (required)")
	expected := fs.Int64("expected-generation", -1, "explicit desired generation fence (0 for initial intent)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *tenant == "" || *version == "" || *op == "" || *expected < 0 || readerDSN == "" || publisherDSN == "" {
		fmt.Fprintln(errOut, "tenant, version, operation, expected generation and both config capabilities required")
		return 2
	}

	readerDB, err := sql.Open("postgres", readerDSN)
	if err != nil {
		fmt.Fprintln(errOut, "configuration reader unavailable")
		return 1
	}
	defer readerDB.Close()
	readerDB.SetMaxOpenConns(1)
	publisherDB, err := sql.Open("postgres", publisherDSN)
	if err != nil {
		fmt.Fprintln(errOut, "publication capability unavailable")
		return 1
	}
	defer publisherDB.Close()
	publisherDB.SetMaxOpenConns(1)
	reader, err := configsnapshot.NewRegistryReader(readerDB)
	if err != nil {
		fmt.Fprintln(errOut, "configuration reader unavailable")
		return 1
	}
	publisher, err := configsnapshot.NewPublisher(publisherDB)
	if err != nil {
		fmt.Fprintln(errOut, "publication capability unavailable")
		return 1
	}

	intent, err := campaign.RequestPublication(ctx, reader, publisher, campaign.PublicationRequest{
		TenantID: *tenant, SnapshotVersion: *version, OperationID: *op, ExpectedGeneration: *expected,
	})
	if err != nil {
		// A server-side commit may have succeeded even when its response was
		// lost. Retry the exact operation only; never reveal DB/driver details.
		fmt.Fprintln(errOut, "publication request failed; retry only the exact operation if outcome is uncertain")
		return 1
	}
	if err := json.NewEncoder(out).Encode(intent); err != nil {
		fmt.Fprintln(errOut, "write publication receipt failed; retry only the exact operation")
		return 1
	}
	return 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv("ADTECH_CONFIG_READER_DSN"), os.Getenv("ADTECH_CONFIG_PUBLISHER_DSN"), os.Stdout, os.Stderr))
}
