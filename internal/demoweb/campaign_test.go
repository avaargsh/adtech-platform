package demoweb

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/campaignstatus"
)

func TestCampaignStatusReadOnlyContract(t *testing.T) {
	version := "runtime-sha256:" + strings.Repeat("a", 64)
	calls := 0
	budget := func(context.Context) (string, error) { return "budget", nil }
	trade := func(context.Context, string, string) (string, error) { return "trade", nil }
	read := func(_ context.Context, view, requested string) (campaignstatus.Observation, error) {
		calls++
		if view == "historical" && requested != version {
			t.Fatal("wrong historical identity")
		}
		if view == "effective" {
			return campaignstatus.Observation{}, errors.New("secret DSN")
		}
		return campaignstatus.Observation{TenantID: "preview", View: view, RequestedRuntimeVersion: requested}, nil
	}
	h := NewHandlerWithCampaign(budget, trade, read)
	for _, tc := range []struct {
		method, path, origin string
		code int
		want string
	}{
		{"GET", "/api/v1/campaign/status?view=desired", "", 200, `"found":false`},
		{"GET", "/api/v1/campaign/status?view=historical&runtime_version="+version, "", 200, version},
		{"GET", "/api/v1/campaign/status?view=effective", "", 503, "evidence_unavailable"},
		{"GET", "/api/v1/campaign/status?view=desired&tenant=other", "", 400, "invalid_query"},
		{"GET", "/api/v1/campaign/status?view=desired&view=effective", "", 400, "invalid_query"},
		{"GET", "/api/v1/campaign/status?view=historical", "", 400, "invalid_query"},
		{"GET", "/api/v1/campaign/status?view=historical&runtime_version=bad", "", 400, "invalid_query"},
		{"GET", "/api/v1/campaign/status?view=desired&runtime_version=", "", 400, "invalid_query"},
		{"GET", "/api/v1/campaign/status?view=serving", "", 400, "invalid_query"},
		{"POST", "/api/v1/campaign/status?view=desired", "", 405, "read_only"},
		{"GET", "/api/v1/campaign/status?view=desired", "https://evil.example", 403, "local_origin_required"},
	} {
		req := httptest.NewRequest(tc.method, "http://"+Host+tc.path, nil)
		req.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), "secret DSN") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: got %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	if calls != 3 { t.Fatalf("unexpected read count %d", calls) }
	w := httptest.NewRecorder()
	NewHandler(budget, trade).ServeHTTP(w, httptest.NewRequest("GET", "http://"+Host+"/api/v1/campaign/status?view=desired", nil))
	if w.Code != 404 { t.Fatalf("default console exposes campaign: %d", w.Code) }
}
