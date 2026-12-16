package demoweb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadOnlyRoutes(t *testing.T) {
	calls := 0
	h := NewHandler(func(context.Context) (map[string]string, error) {
		calls++
		return map[string]string{"available_nano": "9223372036854775807"}, nil
	}, func(_ context.Context, a, i string) (map[string]string, error) {
		calls++
		return map[string]string{"auction_id": a, "impression_id": i}, nil
	})
	for _, tc := range []struct{ path, want string }{
		{"/api/v1/budget", `"available_nano":"9223372036854775807"`},
		{"/api/v1/trade?auction_id=a&impression_id=i", `"auction_id":"a"`},
	} {
		r := httptest.NewRequest("GET", "http://"+Host+tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
		}
	}
	if calls != 2 {
		t.Fatalf("expected two reads, got %d", calls)
	}
}

func TestRejectsBeforeReading(t *testing.T) {
	read := func(context.Context) (string, error) { t.Fatal("unexpected read"); return "", nil }
	h := NewHandler(read, func(context.Context, string, string) (string, error) { return read(context.Background()) })
	for _, tc := range []struct {
		method, host, path, origin, site string
		code                             int
	}{
		{"GET", "evil.example", "/api/v1/budget", "", "", 403},
		{"GET", Host, "/api/v1/budget", "https://evil.example", "", 403},
		{"GET", Host, "/api/v1/budget", "", "cross-site", 403},
		{"GET", Host, "/api/v1/budget", "", "same-site", 403},
		{"POST", Host, "/api/v1/budget", "", "", 405},
		{"GET", Host, "/api/v1/budget?tenant=other", "", "", 400},
		{"GET", Host, "/api/v1/trade?auction_id=a", "", "", 400},
		{"GET", Host, "/api/v1/trade?auction_id=a&auction_id=b&impression_id=i", "", "", 400},
		{"GET", Host, "/api/v1/trade?auction_id=%00&impression_id=i", "", "", 400},
		{"GET", Host, "/api/v1/trade?auction_id=a&impression_id=i&tenant=x", "", "", 400},
		{"GET", Host, "/reset", "", "", 404},
	} {
		r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%+v: got %d", tc, w.Code)
		}
	}
}

func TestReadFailureHidesDetails(t *testing.T) {
	read := func(context.Context) (string, error) { return "partial", errors.New("secret dsn") }
	h := NewHandler(read, func(context.Context, string, string) (string, error) { return read(context.Background()) })
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+Host+"/api/v1/budget", nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "partial") {
		t.Fatalf("unsafe failure: %d %s", w.Code, w.Body.String())
	}
}
