package openrtb

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/rtbprice"
)

var errResponse = errors.New("invalid or unsupported synthetic OpenRTB response")

// validResponseContext validates shape, not provenance. The trusted offline
// caller must supply the result of Normalize and its configured buyer seat.
func validResponseContext(n Normalized, seat string) bool {
	if _, ok := identifier(seat); !ok {
		return false
	}
	if _, ok := identifier(n.Request.AuctionID); !ok {
		return false
	}
	if _, ok := identifier(n.Request.ImpressionID); !ok {
		return false
	}
	if n.Width <= 0 || n.Width > maxDimension || n.Height <= 0 || n.Height > maxDimension ||
		n.Timeout <= 0 || n.Timeout > maxTimeout {
		return false
	}
	_, _, err := auction.Clear(n.Request.Auction, nil)
	return err == nil
}

func validResponseQuote(n Normalized, q demand.Quote) bool {
	_, ok := identifier(q.BidID)
	return ok && q.Currency == n.Request.Auction.Currency && q.Price > 0 && q.Price >= n.Request.Auction.Floor
}

// DecodeResponse accepts the negotiated single-seat, single-banner quote
// profile. Only a bodyless 204 is a no-bid. Errors never return partial quotes.
// It does not execute notices, render ads, or authorize financial operations.
func DecodeResponse(n Normalized, seat string, status int, data []byte) (demand.Quote, bool, error) {
	zero := demand.Quote{}
	if !validResponseContext(n, seat) {
		return zero, false, errResponse
	}
	if status == http.StatusNoContent && len(data) == 0 {
		return zero, false, nil
	}
	if status != http.StatusOK || len(data) == 0 || len(data) > MaxRequestBytes || !utf8.Valid(data) {
		return zero, false, errResponse
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	value, err := readValue(d, 0)
	if err != nil {
		return zero, false, errResponse
	}
	if _, err := d.Token(); err != io.EOF {
		return zero, false, errResponse
	}
	root, ok := object(value, "id", "seatbid", "cur")
	if !ok {
		return zero, false, errResponse
	}
	aid, ok := identifier(root["id"])
	if !ok || aid != n.Request.AuctionID {
		return zero, false, errResponse
	}
	cur := "USD"
	if raw, exists := root["cur"]; exists {
		cur, ok = currency(raw)
		if !ok {
			return zero, false, errResponse
		}
	}
	if cur != n.Request.Auction.Currency {
		return zero, false, errResponse
	}
	one, ok := singleton(root["seatbid"])
	if !ok {
		return zero, false, errResponse
	}
	s, ok := object(one, "seat", "bid")
	if !ok {
		return zero, false, errResponse
	}
	sid, ok := identifier(s["seat"])
	if !ok || sid != seat {
		return zero, false, errResponse
	}
	one, ok = singleton(s["bid"])
	if !ok {
		return zero, false, errResponse
	}
	b, ok := object(one, "id", "impid", "price", "w", "h", "mtype")
	if !ok {
		return zero, false, errResponse
	}
	bid, bok := identifier(b["id"])
	iid, iok := identifier(b["impid"])
	w, wok := positive(b["w"], maxDimension)
	h, hok := positive(b["h"], maxDimension)
	_, mok := positive(b["mtype"], 1)
	if !bok || !iok || iid != n.Request.ImpressionID || !wok || !hok ||
		int(w) != n.Width || int(h) != n.Height || !mok {
		return zero, false, errResponse
	}
	raw, ok := b["price"].(json.Number)
	if !ok {
		return zero, false, errResponse
	}
	price, err := rtbprice.ParseCPM(json.RawMessage(raw))
	if err != nil {
		return zero, false, errResponse
	}
	q := demand.Quote{BidID: bid, Currency: cur, Price: auction.Price(price)}
	if !validResponseQuote(n, q) {
		return zero, false, errResponse
	}
	return q, true, nil
}

type wireBid struct {
	ID string `json:"id"`
	ImpressionID string `json:"impid"`
	Price json.Number `json:"price"`
	Width int `json:"w"`
	Height int `json:"h"`
	MediaType int `json:"mtype"`
}

type wireSeat struct {
	Seat string `json:"seat"`
	Bids []wireBid `json:"bid"`
}

type wireResponse struct {
	ID string `json:"id"`
	Seats []wireSeat `json:"seatbid"`
	Currency string `json:"cur"`
}

// EncodeResponse emits a deterministic fixture response. A nil quote means
// 204 with no body. A quote is an offer, not a winning bid or delivery receipt.
// Decimal CPM uses integer division and remainder, including at MaxInt64.
func EncodeResponse(n Normalized, seat string, q *demand.Quote) (int, []byte, error) {
	if !validResponseContext(n, seat) {
		return 0, nil, errResponse
	}
	if q == nil {
		return http.StatusNoContent, nil, nil
	}
	if !validResponseQuote(n, *q) {
		return 0, nil, errResponse
	}
	p := int64(q.Price)
	b := wireBid{
		ID: q.BidID, ImpressionID: n.Request.ImpressionID,
		Price: json.Number(fmt.Sprintf("%d.%06d", p/1000000, p%1000000)),
		Width: n.Width, Height: n.Height, MediaType: 1,
	}
	body, err := json.Marshal(wireResponse{
		ID: n.Request.AuctionID, Currency: q.Currency,
		Seats: []wireSeat{{Seat: seat, Bids: []wireBid{b}}},
	})
	if err != nil || len(body) > MaxRequestBytes {
		return 0, nil, errResponse
	}
	return http.StatusOK, body, nil
}
