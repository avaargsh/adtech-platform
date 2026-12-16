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

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

type observation struct {
	TenantID        string   `json:"tenant_id"`
	View            string   `json:"view"`
	Found           bool     `json:"found"`
	Generation      int64    `json:"generation,omitempty"`
	SnapshotVersion string   `json:"snapshot_version,omitempty"`
	RuntimeVersion  string   `json:"runtime_version,omitempty"`
	WorkerIDs       []string `json:"worker_ids,omitempty"`
	ServingVerified bool     `json:"serving_verified"`
	RequestedRuntimeVersion string `json:"requested_runtime_version,omitempty"`
	Routes []configsnapshot.Route `json:"routes,omitempty"`
}

type readerFunc func(context.Context, string, string, string, string) (observation, error)

func readObservation(ctx context.Context, view, tenant, dsn, runtimeVersion string) (observation, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return observation{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	switch view {
	case "desired":
		reader, err := configsnapshot.NewRegistryReader(db)
		if err != nil {
			return observation{}, err
		}
		generation, snapshot, found, err := reader.Desired(ctx, tenant)
		if err != nil || !found {
			return observation{}, err
		}
		return observation{Found: true, Generation: generation, SnapshotVersion: snapshot.Version()}, nil
	case "effective":
		reader, err := configsnapshot.NewRuntimeRegistryReader(db)
		if err != nil {
			return observation{}, err
		}
		a, _, _, found, err := reader.EffectiveRuntime(ctx, tenant)
		if err != nil || !found {
			return observation{}, err
		}
		return observation{Found: true, Generation: a.Generation, SnapshotVersion: a.SnapshotVersion, RuntimeVersion: a.RuntimeVersion, WorkerIDs: a.WorkerIDs}, nil
	case "historical":
		reader, err := configsnapshot.NewRuntimeRegistryReader(db)
		if err != nil {
			return observation{}, err
		}
		manifest, snapshot, found, err := reader.Get(ctx, tenant, runtimeVersion)
		if err != nil || !found {
			return observation{}, err
		}
		if manifest == nil || snapshot == nil || manifest.TenantID() != tenant || snapshot.TenantID() != tenant || manifest.Version() != runtimeVersion {
			return observation{}, fmt.Errorf("historical configuration identity mismatch")
		}
		return observation{Found: true, RuntimeVersion: manifest.Version(), SnapshotVersion: snapshot.Version(), Routes: snapshot.Routes()}, nil
	default:
		return observation{}, fmt.Errorf("invalid status view")
	}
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
