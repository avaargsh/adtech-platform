// adtech-campaign-register-runtime registers immutable synthetic runtime
// content only, using the existing restricted control registry capabilities.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/avaargsh/adtech-platform/internal/campaign"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

func execute(ctx context.Context, args []string, in io.Reader, out io.Writer, readerDSN, writerDSN string) error {
	fs := flag.NewFlagSet("adtech-campaign-register-runtime", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tenant := fs.String("tenant", "", "trusted tenant")
	snapshot := fs.String("snapshot-version", "", "exact registered snapshot version")
	runtime := fs.String("runtime-version", "", "exact reviewed runtime version")
	if len(args) != 6 { return errors.New("require three explicit identity flag/value pairs") }
	seen := map[string]bool{}
	for i := 0; i < len(args); i += 2 {
		name := args[i]
		if len(name) < 2 || name[0] != '-' || fs.Lookup(name[1:]) == nil || seen[name] {
			return errors.New("invalid or repeated identity flag")
		}
		seen[name] = true
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *tenant == "" ||
		*snapshot == "" || *runtime == "" || readerDSN == "" || writerDSN == "" {
		return errors.New("three trusted identities and two restricted registry DSNs required")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	readDB, err := sql.Open("postgres", readerDSN)
	if err != nil { return errors.New("configuration reader unavailable") }
	defer readDB.Close()
	readDB.SetMaxOpenConns(1)
	writeDB, err := sql.Open("postgres", writerDSN)
	if err != nil { return errors.New("runtime writer unavailable") }
	defer writeDB.Close()
	writeDB.SetMaxOpenConns(1)
	reader, err := configsnapshot.NewRegistryReader(readDB)
	if err != nil { return errors.New("configuration reader unavailable") }
	writer, err := configsnapshot.NewRuntimeRegistryWriter(writeDB)
	if err != nil { return errors.New("runtime writer unavailable") }
	m, err := campaign.RegisterRuntimeJSON(ctx, in, *tenant, *snapshot, *runtime, reader, writer)
	if err != nil { return errors.New("runtime registration failed; no receipt available") }
	return json.NewEncoder(out).Encode(struct {
		TenantID string `json:"tenant_id"`
		SnapshotVersion string `json:"snapshot_version"`
		RuntimeVersion string `json:"runtime_version"`
		Status string `json:"status"`
	}{m.TenantID(), *snapshot, m.Version(), "registered"})
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := execute(ctx, os.Args[1:], os.Stdin, os.Stdout,
		os.Getenv("ADTECH_CONFIG_READER_DSN"), os.Getenv("ADTECH_RUNTIME_WRITER_DSN")); err != nil {
		fmt.Fprintln(os.Stderr, "campaign runtime register:", err)
		os.Exit(1)
	}
}
