// Package openrtb normalizes a deliberately narrow, non-billable synthetic
// OpenRTB 2.6 request profile. It never performs bidding or financial writes.
package openrtb

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/rtbprice"
)

const (
	MaxRequestBytes = 16 << 10
	maxDepth = 8
	maxDimension = 10000
	maxTimeout = time.Minute
)

var errProfile = errors.New("invalid or unsupported synthetic OpenRTB request")

// Normalized retains the banner dimensions and relative timeout alongside
// the internal request. It is not a permission to deliver or charge.
type Normalized struct {
	Request demand.Request
	Width, Height int
	Timeout time.Duration
}

// readValue bounds nesting and rejects duplicate keys (including escaped
// equivalents) and null at every level. UseNumber preserves decimal tokens.
func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > maxDepth { return nil, errProfile }
	t, err := d.Token()
	if err != nil || t == nil { return nil, errProfile }
	switch t {
	case json.Delim('{'):
		m := map[string]any{}
		for d.More() {
			key, err := d.Token()
			s, ok := key.(string)
			if err != nil || !ok { return nil, errProfile }
			if _, exists := m[s]; exists { return nil, errProfile }
			v, err := readValue(d, depth+1)
			if err != nil { return nil, err }
			m[s] = v
		}
		if t, err := d.Token(); err != nil || t != json.Delim('}') { return nil, errProfile }
		return m, nil
	case json.Delim('['):
		var a []any
		for d.More() {
			v, err := readValue(d, depth+1)
			if err != nil { return nil, err }
			a = append(a, v)
		}
		if t, err := d.Token(); err != nil || t != json.Delim(']') { return nil, errProfile }
		return a, nil
	default:
		switch t.(type) {
		case string, json.Number, bool:
			return t, nil
		default:
			return nil, errProfile
		}
	}
}

func object(v any, fields ...string) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok { return nil, false }
	for k := range m {
		allowed := false
		for _, f := range fields { if k == f { allowed = true; break } }
		if !allowed { return nil, false }
	}
	return m, true
}

func singleton(v any) (any, bool) {
	a, ok := v.([]any)
	if !ok || len(a) != 1 { return nil, false }
	return a[0], true
}

func positive(v any, max int64) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok { return 0, false }
	i, err := strconv.ParseInt(string(n), 10, 64)
	return i, err == nil && i > 0 && i <= max
}

func identifier(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || len(s) == 0 || len(s) > 128 || strings.TrimSpace(s) != s { return "", false }
	for _, c := range s { if c < 33 || c > 126 { return "", false } }
	return s, true
}

func currency(v any) (string, bool) {
	s, ok := v.(string)
	if !ok { return "", false }
	_, _, err := auction.Clear(auction.Request{Currency:s}, nil)
	return s, err == nil
}

func dimensions(v any) (int, int, bool) {
	m, ok := object(v, "w", "h", "format")
	if !ok { return 0, 0, false }
	if f, exists := m["format"]; exists {
		if len(m) != 1 { return 0, 0, false }
		one, ok := singleton(f)
		if !ok { return 0, 0, false }
		m, ok = object(one, "w", "h")
		if !ok { return 0, 0, false }
	}
	w, wok := positive(m["w"], maxDimension)
	h, hok := positive(m["h"], maxDimension)
	return int(w), int(h), wok && hok
}

// Normalize accepts only explicit first-price, test=1, single banner
// impressions in a pre-negotiated currency. The caller must independently
// enforce deadlines and must never send these non-billable requests to a
// financial authorization path. Every error returns a zero result.
func Normalize(data []byte, configuredCurrency string, ceiling time.Duration) (Normalized, error) {
	if len(data) == 0 || len(data) > MaxRequestBytes || !utf8.Valid(data) || ceiling <= 0 || ceiling > maxTimeout {
		return Normalized{}, errProfile
	}
	if _, ok := currency(configuredCurrency); !ok { return Normalized{}, errProfile }
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	value, err := readValue(d, 0)
	if err != nil { return Normalized{}, errProfile }
	if _, err := d.Token(); err != io.EOF { return Normalized{}, errProfile }
	root, ok := object(value, "id", "imp", "test", "at", "tmax", "cur")
	if !ok { return Normalized{}, errProfile }
	if _, ok := positive(root["test"], 1); !ok { return Normalized{}, errProfile }
	if _, ok := positive(root["at"], 1); !ok { return Normalized{}, errProfile }
	aid, ok := identifier(root["id"])
	if !ok { return Normalized{}, errProfile }
	if raw, exists := root["cur"]; exists {
		a, ok := raw.([]any)
		if !ok || len(a) == 0 { return Normalized{}, errProfile }
		seen := map[string]bool{}
		for _, v := range a {
			c, ok := currency(v)
			if !ok || seen[c] { return Normalized{}, errProfile }
			seen[c] = true
		}
		if !seen[configuredCurrency] { return Normalized{}, errProfile }
	}
	timeout := ceiling
	if raw, exists := root["tmax"]; exists {
		ms, ok := positive(raw, int64(maxTimeout/time.Millisecond))
		if !ok { return Normalized{}, errProfile }
		if t := time.Duration(ms)*time.Millisecond; t < timeout { timeout = t }
	}
	one, ok := singleton(root["imp"])
	if !ok { return Normalized{}, errProfile }
	imp, ok := object(one, "id", "banner", "bidfloor", "bidfloorcur")
	if !ok { return Normalized{}, errProfile }
	iid, ok := identifier(imp["id"])
	if !ok { return Normalized{}, errProfile }
	w, h, ok := dimensions(imp["banner"])
	if !ok { return Normalized{}, errProfile }
	floorCurrency := "USD"
	if raw, exists := imp["bidfloorcur"]; exists {
		floorCurrency, ok = currency(raw)
		if !ok { return Normalized{}, errProfile }
	}
	if floorCurrency != configuredCurrency { return Normalized{}, errProfile }
	var floor int64
	if raw, exists := imp["bidfloor"]; exists {
		n, ok := raw.(json.Number)
		if !ok { return Normalized{}, errProfile }
		floor, err = rtbprice.ParseCPM(json.RawMessage(n))
		if err != nil { return Normalized{}, errProfile }
	}
	a := auction.Request{Currency: configuredCurrency, Floor: auction.Price(floor)}
	if _, _, err := auction.Clear(a, nil); err != nil { return Normalized{}, errProfile }
	return Normalized{Request: demand.Request{AuctionID: aid, ImpressionID: iid, Auction: a}, Width: w, Height: h, Timeout: timeout}, nil
}
