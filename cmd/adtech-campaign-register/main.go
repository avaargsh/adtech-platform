// adtech-campaign-register stores a compiled Campaign snapshot in the
// existing immutable control registry. It never publishes or activates it.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/avaargsh/adtech-platform/internal/campaign"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

const (
	writerDSNEnv = "ADTECH_CONFIG_WRITER_DSN"
	registrationTimeout = 15 * time.Second
)

func run(ctx context.Context, in io.Reader, out io.Writer, writer campaign.SnapshotWriter) error {
	snapshot, err := campaign.RegisterJSON(ctx, in, writer)
	if err != nil {
		// Keep database/driver details and connection material out of CLI output.
		return errors.New("campaign registration failed")
	}
	result := struct {
		TenantID string `json:"tenant_id"`
		Version  string `json:"snapshot_version"`
		Status   string `json:"status"`
	}{snapshot.TenantID(), snapshot.Version(), "registered"}
	return json.NewEncoder(out).Encode(result)
}

func execute() error {
	if len(os.Args) != 1 {
		return errors.New("usage: adtech-campaign-register < compiled-campaign.json")
	}
	dsn := os.Getenv(writerDSNEnv)
	if dsn == "" {
		return errors.New("ADTECH_CONFIG_WRITER_DSN is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), registrationTimeout)
	defer cancel()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return errors.New("invalid configuration registry writer")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)
	if err := db.PingContext(ctx); err != nil {
		return errors.New("configuration registry unavailable")
	}
	writer, err := configsnapshot.NewRegistryWriter(db)
	if err != nil {
		return errors.New("configuration registry writer unavailable")
	}
	return run(ctx, os.Stdin, os.Stdout, writer)
}

func main() {
	if err := execute(); err != nil {
		fmt.Fprintln(os.Stderr, "campaign register:", err)
		os.Exit(1)
	}
}
