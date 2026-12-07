// Package httpdsp implements the private synthetic DSP HTTP contract.
// It is not an OpenRTB wire adapter.
package httpdsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/rtbprice"
)

const MaxResponseBytes = 64 << 10

type Bidder struct {
	endpoint string
	client   *http.Client
}

// New accepts only a trusted deployment-configured endpoint. It does not
// authorize arbitrary destinations; enforce egress policy outside this package.
func New(endpoint string, timeout time.Duration) (*Bidder, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || timeout <= 0 {
		return nil, errors.New("invalid configured DSP endpoint or timeout")
	}
	return &Bidder{endpoint: u.String(), client: &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

type wireRequest struct {
	AuctionID     string        `json:"auction_id"`
	ImpressionID  string        `json:"impression_id"`
	Currency      string        `json:"currency"`
	FloorMicroCPM auction.Price `json:"floor_micro_cpm"`
}

func (b *Bidder) Bid(ctx context.Context, r demand.Request) (demand.Quote, bool, error) {
	empty := demand.Quote{}
	if err := ctx.Err(); err != nil {
		return empty, false, err
	}
	if r.AuctionID == "" || r.ImpressionID == "" {
		return empty, false, errors.New("missing request identity")
	}
	if _, _, err := auction.Clear(r.Auction, nil); err != nil {
		return empty, false, err
	}
	payload, err := json.Marshal(wireRequest{r.AuctionID, r.ImpressionID, r.Auction.Currency, r.Auction.Floor})
	if err != nil {
		return empty, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, bytes.NewReader(payload))
	if err != nil {
		return empty, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return empty, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return empty, false, ctx.Err()
	}
	if resp.StatusCode != http.StatusOK {
		return empty, false, errors.New("unexpected DSP HTTP status")
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return empty, false, errors.New("unexpected DSP response media type")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return empty, false, err
	}
	if len(data) > MaxResponseBytes {
		return empty, false, errors.New("DSP response exceeds size limit")
	}
	q, err := decodeQuote(data, r)
	if err != nil {
		return empty, false, err
	}
	if err := ctx.Err(); err != nil {
		return empty, false, err
	}
	return q, true, nil
}

// Parse exactly the five private contract fields. Reject duplicate keys instead
// of silently accepting a last-writer-wins price or identity.
func decodeQuote(data []byte, r demand.Request) (demand.Quote, error) {
	invalid := errors.New("invalid or unbound DSP quote")
	empty := demand.Quote{}
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return empty, invalid
	}
	values := make(map[string]json.RawMessage, 5)
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return empty, invalid
		}
		key, ok := t.(string)
		if !ok {
			return empty, invalid
		}
		switch key {
		case "auction_id", "impression_id", "bid_id", "currency", "price":
		default:
			return empty, invalid
		}
		if _, exists := values[key]; exists {
			return empty, invalid
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return empty, invalid
		}
		values[key] = raw
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || len(values) != 5 {
		return empty, invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return empty, invalid
	}
	var aid, iid, bid, currency string
	if json.Unmarshal(values["auction_id"], &aid) != nil || json.Unmarshal(values["impression_id"], &iid) != nil ||
		json.Unmarshal(values["bid_id"], &bid) != nil || json.Unmarshal(values["currency"], &currency) != nil ||
		aid != r.AuctionID || iid != r.ImpressionID || bid == "" || currency != r.Auction.Currency {
		return empty, invalid
	}
	price, err := rtbprice.ParseCPM(values["price"])
	if err != nil || price <= 0 || auction.Price(price) < r.Auction.Floor {
		return empty, invalid
	}
	return demand.Quote{BidID: bid, Currency: currency, Price: auction.Price(price)}, nil
}
