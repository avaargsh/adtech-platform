package gateway

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/demand"
)

// Invalid transaction identities must be rejected before either DSP fanout
// or history-first selection, not left for the financial store to reject.
func TestAuctionIdentityRejectsNULBeforeRouting(t *testing.T) {
	direct := handler(t, stub(func(context.Context, demand.Request) (demand.Quote, bool, error) {
		t.Error("invalid identity reached demand")
		return demand.Quote{}, false, nil
	}))
	history, err := NewHistoricalFirst(1,
		func(context.Context, demand.Request) (http.Handler, bool, error) {
			t.Error("invalid identity reached historical selector")
			return nil, false, nil
		},
		func(context.Context, demand.Request) (http.Handler, error) {
			t.Error("invalid identity reached first-auction selector")
			return nil, nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []struct {
		name string
		h    http.Handler
	}{{"direct", direct}, {"history-first", history}} {
		for _, tc := range []struct {
			name string
			body string
		}{
			{"auction", strings.Replace(valid, `"a"`, `"a\u0000b"`, 1)},
			{"impression", strings.Replace(valid, `"i"`, `"i\u0000b"`, 1)},
			{"nul-only", strings.Replace(valid, `"a"`, `"\u0000"`, 1)},
		} {
			t.Run(endpoint.name+"/"+tc.name, func(t *testing.T) {
				w := send(endpoint.h, "POST", "/v1/auction", "application/json", tc.body)
				if w.Code != http.StatusBadRequest {
					t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestAuctionIdentityPreservesExistingUnicode(t *testing.T) {
	req, err := decodeRequest(strings.NewReader(strings.Replace(valid, `"a"`, `"广告-1"`, 1)))
	if err != nil || req.AuctionID != "广告-1" {
		t.Fatalf("valid identity changed: %#v, %v", req, err)
	}
}
