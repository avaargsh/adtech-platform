// adtech-demo-evidence reads persisted synthetic preview evidence only.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/avaargsh/adtech-platform/internal/demoview"
	_ "github.com/lib/pq"
)

const usage = "usage: adtech-demo-evidence budget | trade AUCTION_ID IMPRESSION_ID"

func run(ctx context.Context, args []string, dsn string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	budget := len(args) == 1 && args[0] == "budget"
	trade := len(args) == 3 && args[0] == "trade"
	if (!budget && !trade) || dsn == "" {
		fmt.Fprintln(stderr, usage)
		fmt.Fprintln(stderr, "preview audit connection and valid command required")
		return 2
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		fmt.Fprintln(stderr, "preview audit unavailable")
		return 1
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var report any
	if budget {
		report, err = demoview.ReadPreviewBudget(ctx, db)
	} else {
		report, err = demoview.ReadPreviewTrade(ctx, db, args[1], args[2])
	}
	if err != nil {
		// Never expose database driver errors, credentials or SQL to the operator output.
		fmt.Fprintln(stderr, "preview evidence unavailable; no report returned")
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		fmt.Fprintln(stderr, "write evidence report failed")
		return 1
	}
	return 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv("ADTECH_DEMO_EVIDENCE_DSN"), os.Stdout, os.Stderr))
}
