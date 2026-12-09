package openrtb

import (
	"strings"
	"testing"
	"time"
)

const valid = `{"id":"auction-1","test":1,"at":1,"imp":[{"id":"imp-1","banner":{"w":300,"h":250},"bidfloor":1.234567}],"tmax":80}`

func TestNormalize(t *testing.T) {
	for _, input := range []string{valid, strings.Replace(valid, `"w":300,"h":250`, `"format":[{"w":300,"h":250}]`, 1)} {
		n, err := Normalize([]byte(input), "USD", 50*time.Millisecond)
		if err != nil { t.Fatal(err) }
		if n.Request.AuctionID != "auction-1" || n.Request.ImpressionID != "imp-1" || n.Request.Auction.Currency != "USD" || n.Request.Auction.Floor != 1234567 || n.Width != 300 || n.Height != 250 || n.Timeout != 50*time.Millisecond {
			t.Fatalf("wrong normalization: %+v", n)
		}
	}
	n, err := Normalize([]byte(strings.ReplaceAll(strings.ReplaceAll(valid, `,"bidfloor":1.234567`, ""), `,"tmax":80`, "")), "USD", time.Second)
	if err != nil || n.Request.Auction.Floor != 0 || n.Timeout != time.Second { t.Fatal(n, err) }
	cny := strings.Replace(valid, `"bidfloor":1.234567`, `"bidfloor":1.234567,"bidfloorcur":"CNY"`, 1)
	cny = strings.Replace(cny, `"test":1`, `"test":1,"cur":["USD","CNY"]`, 1)
	if n, err := Normalize([]byte(cny), "CNY", time.Second); err != nil || n.Request.Auction.Currency != "CNY" || n.Timeout != 80*time.Millisecond { t.Fatal(n, err) }
}

func TestRejectUnsupported(t *testing.T) {
	cases := []struct{ name, old, replacement string }{
		{"test absent", `"test":1,`, ""},
		{"live", `"test":1`, `"test":0`},
		{"at absent", `"at":1,`, ""},
		{"second price", `"at":1`, `"at":2`},
		{"null test", `"test":1`, `"test":null`},
		{"duplicate key", `"test":1`, `"test":0,"test":1`},
		{"escaped duplicate", `"test":1`, `"test":0,"te\u0073t":1`},
		{"unknown privacy", `"test":1`, `"test":1,"regs":{}`},
		{"currency mismatch", `"test":1`, `"test":1,"cur":["CNY"]`},
		{"duplicate currency", `"test":1`, `"test":1,"cur":["USD","USD"]`},
		{"empty currencies", `"test":1`, `"test":1,"cur":[]`},
		{"floor currency", `"bidfloor":1.234567`, `"bidfloor":1.234567,"bidfloorcur":"CNY"`},
		{"precision", "1.234567", "1.2345678"},
		{"overflow", "1.234567", "9223372036854.775808"},
		{"negative", "1.234567", "-1"},
		{"exponent", "1.234567", "1e0"},
		{"null floor", "1.234567", "null"},
		{"invalid ID", "auction-1", " auction-1"},
		{"null ID", `"auction-1"`, "null"},
		{"zero timeout", `"tmax":80`, `"tmax":0`},
		{"overflow timeout", `"tmax":80`, `"tmax":9223372036854775807`},
		{"unsupported media", `"banner"`, `"video"`},
		{"unknown imp field", `"banner":{`, `"pmp":{},"banner":{`},
		{"size zero", `"w":300`, `"w":0`},
		{"duplicate width", `"w":300`, `"w":100,"w":300`},
		{"mixed sizes", `"w":300,"h":250`, `"w":300,"h":250,"format":[{"w":300,"h":250}]`},
		{"multi format", `"w":300,"h":250`, `"format":[{"w":300,"h":250},{"w":320,"h":50}]`},
		{"multi imp", `"bidfloor":1.234567}]`, `"bidfloor":1.234567},{"id":"imp-2","banner":{"w":1,"h":1}}]`},
	}
	for _, tc := range cases { t.Run(tc.name, func(t *testing.T) {
		input := strings.Replace(valid, tc.old, tc.replacement, 1)
		if input == valid { t.Fatal("invalid test fixture") }
		n, err := Normalize([]byte(input), "USD", time.Second)
		if err == nil || n != (Normalized{}) { t.Fatalf("accepted %q: %+v %v", input, n, err) }
	}) }
	for _, input := range []string{valid+" {}", strings.Repeat(" ", MaxRequestBytes)+valid, strings.Repeat("[", 20)+strings.Repeat("]",20)} {
		if _, err := Normalize([]byte(input), "USD", time.Second); err == nil { t.Fatal("accepted malformed or oversized input") }
	}
	if _, err := Normalize([]byte(valid), "CNY", time.Second); err == nil { t.Fatal("accepted default USD floor in CNY profile") }
	if _, err := Normalize([]byte(valid), "USD", 0); err == nil { t.Fatal("accepted invalid timeout ceiling") }
}

func FuzzNormalize(f *testing.F) {
	f.Add([]byte(valid))
	f.Add([]byte(`{"id":null}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		n, err := Normalize(data, "USD", time.Second)
		if err != nil && n != (Normalized{}) { t.Fatal("partial result on error") }
		if err == nil && (n.Request.Auction.Currency != "USD" || n.Width <= 0 || n.Height <= 0 || n.Timeout <= 0 || n.Timeout > time.Second) { t.Fatal("invalid normalized result") }
	})
}
