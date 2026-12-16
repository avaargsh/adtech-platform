// adtech-campaign-status observes one control-plane view without granting
// trading authority or treating an activation receipt as worker liveness.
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
	"time"

	"github.com/avaargsh/adtech-platform/internal/campaignstatus"
	_ "github.com/lib/pq"
)

type observation = campaignstatus.Observation

type readerFunc func(context.Context, string, string, string, string) (observation, error)

func readObservation(ctx context.Context, view, tenant, dsn, runtimeVersion string) (observation, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return observation{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	return campaignstatus.Read(ctx, db, tenant, view, runtimeVersion)
}

func run(parent context.Context, args []string, configDSN, runtimeDSN string, out, errOut io.Writer, read readerFunc) int {
	fs := flag.NewFlagSet("adtech-campaign-status", flag.ContinueOnError)
	fs.SetOutput(errOut)
	tenant := fs.String("tenant", "", "trusted tenant identity (required)")
	view := fs.String("view", "", "desired, effective or historical (required)")
	runtimeVersion := fs.String("runtime-version", "", "exact immutable runtime version (historical only)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	count := 0
	fs.Visit(func(*flag.Flag) { count++ })
	dsn := configDSN
	if *view == "effective" || *view == "historical" {
		dsn = runtimeDSN
	}
	expectedPairs := 2
	if *view == "historical" {
		expectedPairs = 3
	}
	// Explicit flag/value pairs only; never infer a runtime version.
	if fs.NArg() != 0 || count != expectedPairs || len(args) != expectedPairs*2 || *tenant == "" || (*view != "desired" && *view != "effective" && *view != "historical") || dsn == "" || read == nil ||
		(*view == "historical" && !validHistoricalVersion(*runtimeVersion)) || (*view != "historical" && *runtimeVersion != "") {
		fmt.Fprintln(errOut, "tenant, explicit view, corresponding reader and historical runtime version when required")
		return 2
	}
	for i := 0; i < len(args); i += 2 {
		if args[i] != "-tenant" && args[i] != "-view" && !(*view == "historical" && args[i] == "-runtime-version") {
			fmt.Fprintln(errOut, "use explicit flag/value pairs")
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	o, err := read(ctx, *view, *tenant, dsn, *runtimeVersion)
	if err != nil || ctx.Err() != nil {
		fmt.Fprintln(errOut, "configuration status read failed")
		return 1
	}
	o.TenantID, o.View, o.ServingVerified = *tenant, *view, false
	if *view == "historical" {
		o.RequestedRuntimeVersion = *runtimeVersion
	}
	if err := json.NewEncoder(out).Encode(o); err != nil {
		fmt.Fprintln(errOut, "write configuration observation failed")
		return 1
	}
	return 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv("ADTECH_CONFIG_READER_DSN"), os.Getenv("ADTECH_RUNTIME_READER_DSN"), os.Stdout, os.Stderr, readObservation))
}
