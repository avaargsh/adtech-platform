// Package demoweb exposes only bounded, read-only local preview queries.
package demoweb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/avaargsh/adtech-platform/internal/campaignstatus"
)

// Host is the only supported local browser origin. Do not publish or proxy it.
const Host = "127.0.0.1:8787"

func writeJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		status, data = 503, []byte(`{"error":"evidence_unavailable"}`)
	}
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}

func validKey(s string) bool {
	return len(s) >= 1 && len(s) <= 128 && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && strings.Trim(s, " ") == s
}

// NewHandler does not own a database or create a second source of truth.
// The typed callbacks must be the existing preview readers in the executable.
// Loopback is a trusted local operator boundary, not authentication.
func NewHandler[B, T any](budget func(context.Context) (B, error), trade func(context.Context, string, string) (T, error)) http.Handler {
	return NewHandlerWithCampaign(budget, trade, nil)
}

// CampaignReader is bound to the trusted preview tenant by the executable.
type CampaignReader func(context.Context, string, string) (campaignstatus.Observation, error)

// NewHandlerWithCampaign adds an opt-in read-only configuration observation.
// The default handler exposes only budget and trade evidence.
func NewHandlerWithCampaign[B, T any](budget func(context.Context) (B, error), trade func(context.Context, string, string) (T, error), campaign CampaignReader) http.Handler {
	return NewHandlerWithOperations(budget, trade, campaign, nil)
}

// NewHandlerWithOperations adds an explicit read-only connectivity observation.
func NewHandlerWithOperations[B, T any](budget func(context.Context) (B, error), trade func(context.Context, string, string) (T, error), campaign CampaignReader, operations OperationsReader) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		fail := func(status int, code string) { writeJSON(w, status, map[string]string{"error": code}) }
		origin, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
		if r.Host != Host || (origin != "" && origin != "http://"+Host) || (site != "" && site != "same-origin" && site != "none") {
			fail(403, "local_origin_required")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			fail(405, "read_only")
			return
		}
		if len(r.URL.RawQuery) > 2048 {
			fail(400, "invalid_query")
			return
		}
		if serveAsset(w, r) {
			return
		}
		var report any
		var err error
		switch r.URL.Path {
		case "/api/v1/budget":
			if r.URL.RawQuery != "" {
				fail(400, "invalid_query")
				return
			}
			report, err = budget(r.Context())
		case "/api/v1/trade":
			q, parseErr := url.ParseQuery(r.URL.RawQuery)
			if parseErr != nil || len(q) != 2 || len(q["auction_id"]) != 1 || len(q["impression_id"]) != 1 || !validKey(q.Get("auction_id")) || !validKey(q.Get("impression_id")) {
				fail(400, "invalid_query")
				return
			}
			report, err = trade(r.Context(), q.Get("auction_id"), q.Get("impression_id"))
		case "/api/v1/operations":
			if operations == nil {
				fail(404, "not_found")
				return
			}
			if r.URL.RawQuery != "" {
				fail(400, "invalid_query")
				return
			}
			report = operations(r.Context())
		case "/api/v1/campaign/status":
			if campaign == nil {
				fail(404, "not_found")
				return
			}
			q, parseErr := url.ParseQuery(r.URL.RawQuery)
			view, version := q.Get("view"), q.Get("runtime_version")
			expected := 1
			if view == "historical" {
				expected = 2
			}
			if parseErr != nil || len(q) != expected || len(q["view"]) != 1 ||
				(view == "historical" && len(q["runtime_version"]) != 1) ||
				(view != "historical" && q.Has("runtime_version")) ||
				!campaignstatus.ValidQuery(view, version) {
				fail(400, "invalid_query")
				return
			}
			o, readErr := campaign(r.Context(), view, version)
			if readErr != nil || o.TenantID != "preview" || o.View != view || o.ServingVerified || o.RequestedRuntimeVersion != version {
				fail(503, "evidence_unavailable")
				return
			}
			report = o
		default:
			fail(404, "not_found")
			return
		}
		if err != nil {
			fail(503, "evidence_unavailable")
			return
		}
		writeJSON(w, 200, report)
	})
}
