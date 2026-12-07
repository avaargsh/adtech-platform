package httpdsp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
)

func request() demand.Request {
	return demand.Request{AuctionID: "a", ImpressionID: "i", Auction: auction.Request{Currency: "USD", Floor: 100}}
}

func TestBidAndClear(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["auction_id"] != "a" || body["impression_id"] != "i" || body["floor_micro_cpm"] != float64(100) {
			t.Error("unexpected outbound request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"auction_id":"a","impression_id":"i","bid_id":"b","currency":"USD","price":0.123456}`)
	}))
	defer server.Close()
	b, err := New(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	e, err := demand.New(1, time.Second, []demand.Adapter{{ID: "trusted", Bidder: b}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.Query(context.Background(), request())
	if err != nil {
		t.Fatal(err)
	}
	win, ok, err := auction.Clear(request().Auction, res.Bids)
	if err != nil || !ok || win.BidderID != "trusted" || win.Price != 123456 {
		t.Fatalf("unexpected winner %+v %v %v", win, ok, err)
	}
}

func TestRejectsMalformedOrUnboundResponse(t *testing.T) {
	valid := `{"auction_id":"a","impression_id":"i","bid_id":"b","currency":"USD","price":1}`
	for _, tc := range []struct{ name, body string }{
		{"auction", strings.Replace(valid, `"a"`, `"other"`, 1)},
		{"impression", strings.Replace(valid, `"i"`, `"other"`, 1)},
		{"currency", strings.Replace(valid, "USD", "EUR", 1)},
		{"zero", strings.Replace(valid, ":1}", ":0}", 1)},
		{"below floor", strings.Replace(valid, ":1}", ":0.000099}", 1)},
		{"overprecision", strings.Replace(valid, ":1}", ":0.0000001}", 1)},
		{"quoted", strings.Replace(valid, ":1}", `:"1"}`, 1)},
		{"duplicate", strings.Replace(valid, ":1}", ":1,\"price\":2}", 1)},
		{"extra field", strings.Replace(valid, ":1}", ":1,\"bidder_id\":\"forged\"}", 1)},
		{"trailing JSON", valid + "{}"},
		{"oversize", valid + strings.Repeat(" ", MaxResponseBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			b, err := New(s.URL, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok, err := b.Bid(context.Background(), request()); err == nil || ok {
				t.Fatalf("expected rejection, got %v %v", ok, err)
			}
		})
	}
}

func TestNoBidAndRedirect(t *testing.T) {
	var redirected bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	for _, status := range []int{http.StatusNoContent, http.StatusTemporaryRedirect, http.StatusBadGateway} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status == http.StatusTemporaryRedirect {
				http.Redirect(w, r, target.URL, status)
				return
			}
			w.WriteHeader(status)
		}))
		b, err := New(s.URL, time.Second)
		if err != nil {
			s.Close()
			t.Fatal(err)
		}
		_, ok, err := b.Bid(context.Background(), request())
		s.Close()
		if ok || (err == nil) != (status == http.StatusNoContent) {
			t.Fatalf("status %d: %v %v", status, ok, err)
		}
	}
	if redirected {
		t.Fatal("redirect followed")
	}
}

func TestCanceledContext(t *testing.T) {
	b, err := New("http://127.0.0.1:1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok, err := b.Bid(ctx, request()); err == nil || ok {
		t.Fatal("canceled request accepted")
	}
}

func TestInvalidEndpoint(t *testing.T) {
	for _, endpoint := range []string{"", "file:///tmp/x", "http://", "http://user:pass@localhost", "http://localhost/#x", "http://localhost/?x=y"} {
		if _, err := New(endpoint, time.Second); err == nil {
			t.Fatalf("accepted %q", endpoint)
		}
	}
	if _, err := New("http://localhost", 0); err == nil {
		t.Fatal("accepted zero timeout")
	}
}
