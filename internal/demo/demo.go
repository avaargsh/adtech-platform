// Package demo wires the synthetic trading components into a local-only service.
package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
	"github.com/avaargsh/adtech-platform/internal/rtbprice"
)

func ValidateListen(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	ip := net.ParseIP(host)
	if err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("demo requires a literal loopback listen address")
	}
	return nil
}

func Trading(endpoint string, admission, fanout int, timeout time.Duration) (http.Handler, error) {
	if timeout <= 0 || timeout > 5*time.Second {
		return nil, errors.New("invalid demo timeout")
	}
	b, err := httpdsp.New(endpoint, timeout)
	if err != nil { return nil, err }
	e, err := demand.New(fanout, timeout, []demand.Adapter{{ID: "mock", Bidder: b}})
	if err != nil { return nil, err }
	g, err := gateway.New(e, admission)
	if err != nil { return nil, err }
	m := http.NewServeMux()
	m.HandleFunc("/healthz", health)
	m.Handle("/v1/auction", g)
	return m, nil
}

func health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok\n")
}

// MockDSP returns a fixed synthetic bid, never a real advertisement.
func MockDSP(currency, decimal string) (http.Handler, error) {
	price, err := rtbprice.ParseCPM(json.RawMessage(decimal))
	if err != nil || price <= 0 { return nil, errors.New("invalid mock CPM") }
	if _, _, err := auction.Clear(auction.Request{Currency: currency}, nil); err != nil { return nil, err }
	// Process-local evidence for disposable lifecycle tests. Count every POST
	// reaching /bid, including malformed/no-bid requests, not only winners.
	var bidRequests atomic.Uint64
	m := http.NewServeMux()
	m.HandleFunc("/healthz", health)
	m.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = fmt.Fprintf(w, "# TYPE adtech_mock_dsp_bid_requests_total counter\nadtech_mock_dsp_bid_requests_total %d\n", bidRequests.Load())
	})
	m.HandleFunc("/bid", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		bidRequests.Add(1)
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, gateway.MaxRequestBytes)
		defer r.Body.Close()
		var req struct {
			AuctionID string `json:"auction_id"`
			ImpressionID string `json:"impression_id"`
			Currency string `json:"currency"`
			Floor *int64 `json:"floor_micro_cpm"`
		}
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&req); err != nil {
			http.Error(w, "invalid mock request", http.StatusBadRequest)
			return
		}
		if _, err := d.Token(); err != io.EOF || req.AuctionID == "" || req.ImpressionID == "" || req.Floor == nil || *req.Floor < 0 {
			http.Error(w, "invalid mock request", http.StatusBadRequest)
			return
		}
		if req.Currency != currency || price < *req.Floor {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			AuctionID string `json:"auction_id"`
			ImpressionID string `json:"impression_id"`
			BidID string `json:"bid_id"`
			Currency string `json:"currency"`
			Price json.RawMessage `json:"price"`
		}{req.AuctionID, req.ImpressionID, "mock-bid", currency, json.RawMessage(decimal)})
	})
	return m, nil
}

// Serve configures bounded HTTP I/O and graceful shutdown for a local listener.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	if listener == nil { return errors.New("missing listener") }
	defer listener.Close()
	if handler == nil { return errors.New("missing handler") }
	if err := ValidateListen(listener.Addr().String()); err != nil { return err }
	s := &http.Server{
		Handler: handler, ReadHeaderTimeout: 2*time.Second,
		ReadTimeout: 5*time.Second, WriteTimeout: 12*time.Second,
		IdleTimeout: 30*time.Second, MaxHeaderBytes: 16<<10,
	}
	done := make(chan error, 1)
	go func(){ done <- s.Serve(listener) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) { return nil }
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := s.Shutdown(shutdownCtx)
		if err != nil { _ = s.Close() }
		serveErr := <-done
		if err != nil { return err }
		if !errors.Is(serveErr, http.ErrServerClosed) { return serveErr }
		return nil
	}
}
