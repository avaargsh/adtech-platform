package demoweb

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOperationsReadOnlyContract(t *testing.T) {
	calls := 0
	budget := func(context.Context) (string, error) { return "budget", nil }
	trade := func(context.Context, string, string) (string, error) { return "trade", nil }
	h := NewHandlerWithOperations(budget, trade, nil, func(ctx context.Context) OperationsObservation {
		calls++
		return ObserveOperations(ctx, func(context.Context) error { return errors.New("secret DSN") }, nil, nil)
	})
	for _, tc := range []struct{ method, path, origin string; code int; want string }{
		{"GET", "/api/v1/operations", "", 200, `"source_database":"unavailable"`},
		{"GET", "/api/v1/operations?tenant=other", "", 400, "invalid_query"},
		{"POST", "/api/v1/operations", "", 405, "read_only"},
		{"GET", "/api/v1/operations", "https://evil.example", 403, "local_origin_required"},
	} {
		req := httptest.NewRequest(tc.method, "http://"+Host+tc.path, nil)
		req.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), "secret DSN") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	if calls != 1 { t.Fatalf("unexpected probes: %d", calls) }
	w := httptest.NewRecorder()
	NewHandler(budget, trade).ServeHTTP(w, httptest.NewRequest("GET", "http://"+Host+"/api/v1/operations", nil))
	if w.Code != 404 { t.Fatalf("default handler status %d", w.Code) }
}

func TestObserveOperationsStates(t *testing.T) {
	ok := func(ctx context.Context) error {
		if _, has := ctx.Deadline(); !has { t.Error("probe missing deadline") }
		return nil
	}
	fail := func(context.Context) error { return errors.New("unavailable") }
	before := time.Now()
	o := ObserveOperations(context.Background(), ok, fail, nil)
	if o.SourceDatabase != "reachable" || o.ConfigReader != "unavailable" || o.RuntimeReader != "not_enabled" || o.ObservedAt.Before(before) || o.ObservedAt.After(time.Now()) {
		t.Fatalf("unexpected observation: %+v", o)
	}
}
