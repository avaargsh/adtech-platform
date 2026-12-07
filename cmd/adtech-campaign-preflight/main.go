// adtech-campaign-preflight observes source account/currency compatibility
// for an exact registered campaign snapshot; it grants no serving authority.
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

func run(ctx context.Context, args []string, configDSN, sourceDSN string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("adtech-campaign-preflight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tenant := fs.String("tenant", "", "trusted tenant identity (required)")
	version := fs.String("version", "", "exact registered snapshot version (required)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *tenant == "" || *version == "" || configDSN == "" || sourceDSN == "" {
		fmt.Fprintln(stderr, "tenant, version, config reader and source auditor DSNs required")
		return 2
	}
	configDB, err := sql.Open("postgres", configDSN)
	if err != nil {
		fmt.Fprintln(stderr, "configuration reader unavailable")
		return 1
	}
	defer configDB.Close()
	configDB.SetMaxOpenConns(1)
	sourceDB, err := sql.Open("postgres", sourceDSN)
	if err != nil {
		fmt.Fprintln(stderr, "source auditor unavailable")
		return 1
	}
	defer sourceDB.Close()
	sourceDB.SetMaxOpenConns(1)
	reader, err := configsnapshot.NewRegistryReader(configDB)
	if err != nil {
		fmt.Fprintln(stderr, "configuration reader unavailable")
		return 1
	}
	report, err := campaign.Preflight(ctx, reader, sourceDB, *tenant, *version)
	if err != nil {
		// Never print raw driver errors or connection material.
		fmt.Fprintln(stderr, "campaign preflight failed; no report available")
		return 1
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		fmt.Fprintln(stderr, "write preflight report failed")
		return 1
	}
	if !report.AllMatched {
		return 3
	}
	return 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv("ADTECH_CONFIG_READER_DSN"), os.Getenv("ADTECH_CAMPAIGN_AUDITOR_DSN"), os.Stdout, os.Stderr))
}
