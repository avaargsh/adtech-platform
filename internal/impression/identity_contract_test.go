package impression

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/policyservice"
)

func TestSignedImpressionRejectsMalformedUnicodeBeforePosting(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC)
	calls := 0
	var got policyservice.Impression
	h, err := New(postFunc(func(_ context.Context, e policyservice.Impression) error {
		calls++
		got = e
		return nil
	}), map[string]Credential{"producer": {TenantID: "t", CreativeID: "creative", Secret: key}}, 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.now = func() time.Time { return now }

	for _, field := range []string{`"tenant_id":"t"`, `"auction_id":"a"`, `"impression_id":"i"`, `"event_id":"e"`, `"creative_id":"creative"`} {
		for _, bad := range []string{`"\ud800"`, `"\udc00"`, `"\ud800\u0041"`, `"a\u0000b"`, string([]byte{'"', 0xff, '"'})} {
			raw := strings.Replace(body, field, strings.SplitN(field, ":", 2)[0]+":"+bad, 1)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, signedRequest(raw, "producer", key, now))
			if w.Code != http.StatusBadRequest || calls != 0 {
				t.Fatalf("invalid signed input reached billing or wrong status: %d, calls %d", w.Code, calls)
			}
		}
	}
	for _, tc := range []struct{ wire, want string }{
		{`"\ufffd"`, "�"},
		{`"\ud83d\ude00"`, "😀"},
		{`"\\ud800"`, `\ud800`},
	} {
		before := calls
		raw := strings.Replace(body, `"auction_id":"a"`, `"auction_id":`+tc.wire, 1)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signedRequest(raw, "producer", key, now))
		sum := sha256.Sum256([]byte(raw))
		if w.Code != http.StatusOK || calls != before+1 || got.Key.AuctionID != tc.want || got.PayloadSHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("legitimate identity or exact body digest changed: %d, calls %d, key %q", w.Code, calls, got.Key.AuctionID)
		}
	}
}
