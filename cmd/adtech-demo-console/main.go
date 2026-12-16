// adtech-demo-console serves read-only synthetic evidence on host loopback only.
package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/avaargsh/adtech-platform/internal/campaignstatus"
	"github.com/avaargsh/adtech-platform/internal/demoview"
	"github.com/avaargsh/adtech-platform/internal/demoweb"
	_ "github.com/lib/pq"
)

func run(ctx context.Context) error {
	dsn := os.Getenv("ADTECH_DEMO_EVIDENCE_DSN")
	if dsn == "" {
		return errors.New("preview audit connection required")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return errors.New("preview audit unavailable")
	}
	defer db.Close()
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	// Both control-plane capabilities must be explicitly configured. The
	// existing Compose overlay does not pass either credential by default.
	configDSN, runtimeDSN := os.Getenv("ADTECH_CONFIG_READER_DSN"), os.Getenv("ADTECH_RUNTIME_READER_DSN")
	var campaign demoweb.CampaignReader
	var configProbe, runtimeProbe demoweb.Probe
	if configDSN != "" || runtimeDSN != "" {
		if configDSN == "" || runtimeDSN == "" || configDSN == runtimeDSN || configDSN == dsn || runtimeDSN == dsn {
			return errors.New("distinct configuration read capabilities required")
		}
		configDB, err := sql.Open("postgres", configDSN)
		if err != nil {
			return errors.New("configuration reader unavailable")
		}
		defer configDB.Close()
		configDB.SetMaxOpenConns(2)
		configDB.SetMaxIdleConns(2)
		runtimeDB, err := sql.Open("postgres", runtimeDSN)
		if err != nil {
			return errors.New("runtime reader unavailable")
		}
		defer runtimeDB.Close()
		runtimeDB.SetMaxOpenConns(2)
		runtimeDB.SetMaxIdleConns(2)
		configProbe = configDB.PingContext
		runtimeProbe = runtimeDB.PingContext
		campaign = func(parent context.Context, view, version string) (campaignstatus.Observation, error) {
			ctx, cancel := context.WithTimeout(parent, 2*time.Second)
			defer cancel()
			readerDB := configDB
			if view == "effective" || view == "historical" {
				readerDB = runtimeDB
			}
			return campaignstatus.Read(ctx, readerDB, "preview", view, version)
		}
	}
	address := demoweb.Host
	// Explicit opt-in for the dedicated Compose bridge and loopback-published port.
	if os.Getenv("ADTECH_DEMO_CONSOLE_CONTAINER") == "1" {
		address = "0.0.0.0:8787"
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return errors.New("local preview listener unavailable")
	}
	defer listener.Close()
	handler := demoweb.NewHandlerWithOperations(
		func(ctx context.Context) (demoview.BudgetSnapshot, error) {
			return demoview.ReadPreviewBudget(ctx, db)
		},
		func(ctx context.Context, auctionID, impressionID string) (demoview.TradeSnapshot, error) {
			return demoview.ReadPreviewTrade(ctx, db, auctionID, impressionID)
		},
		campaign,
		func(ctx context.Context) demoweb.OperationsObservation {
			return demoweb.ObserveOperations(ctx, db.PingContext, configProbe, runtimeProbe)
		},
	)
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return errors.New("local evidence server stopped")
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return errors.New("local evidence shutdown incomplete")
		}
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
