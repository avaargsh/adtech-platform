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
	handler := demoweb.NewHandler(
		func(ctx context.Context) (demoview.BudgetSnapshot, error) {
			return demoview.ReadPreviewBudget(ctx, db)
		},
		func(ctx context.Context, auctionID, impressionID string) (demoview.TradeSnapshot, error) {
			return demoview.ReadPreviewTrade(ctx, db, auctionID, impressionID)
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
