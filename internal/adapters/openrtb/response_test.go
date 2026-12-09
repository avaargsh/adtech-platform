package openrtb

import (
	"bytes"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
)

const responseFixture = `{"id":"auction-1","seatbid":[{"seat":"seat-A","bid":[{"id":"bid-1","impid":"imp-1","price":1.234567,"w":300,"h":250,"mtype":1}]}]}`

func responseRequest(t testing.TB) Normalized {
	t.Helper()
	n, err := Normalize([]byte(valid), "USD", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestResponseRoundTrip(t *testing.T) {
	n := responseRequest(t)
	for _, p := range []auction.Price{n.Request.Auction.Floor, 2000000, math.MaxInt64} {
		q := demand.Quote{BidID: "bid-1", Currency: "USD", Price: p}
		status, body, err := EncodeResponse(n, "seat-A", &q)
		if err != nil || status != http.StatusOK {
			t.Fatal(status, err)
		}
		decoded, ok, err := DecodeResponse(n, "seat-A", status, body)
		if err != nil || !ok || decoded != q {
			t.Fatalf("round trip: %s -> %+v %t %v", body, decoded, ok, err)
		}
		_, body2, err := EncodeResponse(n, "seat-A", &q)
		if err != nil || !bytes.Equal(body, body2) {
			t.Fatal("nondeterministic encoding")
		}
	}
	q, ok, err := DecodeResponse(n, "seat-A", http.StatusOK, []byte(responseFixture))
	if err != nil || !ok || q.Price != 1234567 || q.Currency != "USD" || q.BidID != "bid-1" {
		t.Fatal(q, ok, err)
	}
	cnyInput := strings.Replace(valid, `"bidfloor":1.234567`, `"bidfloor":1.234567,"bidfloorcur":"CNY"`, 1)
	cny, err := Normalize([]byte(cnyInput), "CNY", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	q.Currency = "CNY"
	status, body, err := EncodeResponse(cny, "seat-A", &q)
	if err != nil || status != http.StatusOK {
		t.Fatal(status, err)
	}
	if got, ok, err := DecodeResponse(cny, "seat-A", status, body); err != nil || !ok || got != q {
		t.Fatal(got, ok, err)
	}
	if _, _, err := DecodeResponse(cny, "seat-A", http.StatusOK, []byte(responseFixture)); err == nil {
		t.Fatal("default USD accepted for CNY")
	}
}

func TestResponseNoBid(t *testing.T) {
	n := responseRequest(t)
	status, body, err := EncodeResponse(n, "seat-A", nil)
	if err != nil || status != http.StatusNoContent || len(body) != 0 {
		t.Fatal(status, body, err)
	}
	q, ok, err := DecodeResponse(n, "seat-A", status, body)
	if err != nil || ok || q != (demand.Quote{}) {
		t.Fatal(q, ok, err)
	}
	for _, tc := range []struct {
		status int
		body string
	}{
		{204, " "}, {204, "{}"}, {200, ""}, {200, `{"id":"auction-1","nbr":0}`},
		{400, ""}, {500, responseFixture},
	} {
		q, ok, err := DecodeResponse(n, "seat-A", tc.status, []byte(tc.body))
		if err == nil || ok || q != (demand.Quote{}) {
			t.Fatalf("accepted invalid status/body: %+v", tc)
		}
	}
}

func TestResponseReject(t *testing.T) {
	n := responseRequest(t)
	cases := []struct{ name, old, replacement string }{
		{"request mismatch", "auction-1", "auction-2"},
		{"imp mismatch", "imp-1", "imp-2"},
		{"seat mismatch", "seat-A", "seat-B"},
		{"empty bid", "bid-1", ""},
		{"spaced bid", "bid-1", "bid 1"},
		{"floor", "1.234567", "1.234566"},
		{"zero", "1.234567", "0"},
		{"negative", "1.234567", "-1"},
		{"overflow", "1.234567", "9223372036854.775808"},
		{"excess precision", "1.234567", "1.2345678"},
		{"exponent", "1.234567", "2e0"},
		{"quoted price", "1.234567", `"2"`},
		{"null price", "1.234567", "null"},
		{"currency", `"id":"auction-1"`, `"id":"auction-1","cur":"EUR"`},
		{"duplicate", `"price":1.234567`, `"price":2,"price":1.234567`},
		{"escaped duplicate", `"price":1.234567`, `"price":2,"pr\u0069ce":1.234567`},
		{"wrong width", `"w":300`, `"w":301`},
		{"wrong height", `"h":250`, `"h":251`},
		{"wrong media", `"mtype":1`, `"mtype":2`},
		{"missing media", `,"mtype":1`, ""},
		{"notice", `"mtype":1`, `"mtype":1,"nurl":"https://example.invalid/"`},
		{"group", `"seat":"seat-A"`, `"seat":"seat-A","group":1`},
		{"two bids", `"mtype":1}]`, `"mtype":1},{}]`},
		{"two seats", `"mtype":1}]}]`, `"mtype":1}]},{}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.Replace(responseFixture, tc.old, tc.replacement, 1)
			if input == responseFixture {
				t.Fatal("unchanged fixture")
			}
			q, ok, err := DecodeResponse(n, "seat-A", 200, []byte(input))
			if err == nil || ok || q != (demand.Quote{}) {
				t.Fatal(q, ok, err)
			}
		})
	}
	for _, input := range []string{responseFixture+" {}", strings.Repeat(" ", MaxRequestBytes)+responseFixture, strings.Repeat("[", 20)+strings.Repeat("]",20), "\xff"} {
		if q, ok, err := DecodeResponse(n, "seat-A", 200, []byte(input)); err == nil || ok || q != (demand.Quote{}) {
			t.Fatal("accepted malformed or oversized input")
		}
	}
	for _, q := range []demand.Quote{{BidID: "bid-1", Currency: "USD", Price: 1}, {BidID: "bid-1", Currency: "EUR", Price: 2000000}, {BidID: "", Currency: "USD", Price: 2000000}} {
		if status, body, err := EncodeResponse(n, "seat-A", &q); err == nil || status != 0 || len(body) != 0 {
			t.Fatal("encoded invalid quote")
		}
	}
	for _, invalid := range []Normalized{{}, {Request: n.Request, Width: -1, Height: 250, Timeout: n.Timeout}} {
		if _, _, err := EncodeResponse(invalid, "seat-A", nil); err == nil {
			t.Fatal("accepted invalid request context")
		}
		if _, _, err := DecodeResponse(invalid, "seat-A", 204, nil); err == nil {
			t.Fatal("accepted invalid request context")
		}
	}
}

func FuzzResponse(f *testing.F) {
	n := responseRequest(f)
	f.Add([]byte(responseFixture))
	f.Add([]byte("{}"))
	f.Fuzz(func(t *testing.T, data []byte) {
		q, ok, err := DecodeResponse(n, "seat-A", 200, data)
		if err != nil {
			if ok || q != (demand.Quote{}) {
				t.Fatal("partial quote on error")
			}
			return
		}
		if !ok || q.Currency != "USD" || q.Price < n.Request.Auction.Floor {
			t.Fatal("invalid accepted quote")
		}
		status, body, err := EncodeResponse(n, "seat-A", &q)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok, err := DecodeResponse(n, "seat-A", status, body); err != nil || !ok || got != q {
			t.Fatal(got, ok, err)
		}
	})
}
