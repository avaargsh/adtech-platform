package auction

import "testing"

func TestClearFirstPrice(t *testing.T) {
	req := Request{Currency: "USD", Floor: 100}
	bids := []Bid{{"b", "2", "USD", 200}, {"a", "1", "USD", 300}}
	got, ok, err := Clear(req, bids)
	if err != nil || !ok || got.BidID != "1" || got.Price != 300 {
		t.Fatalf("expected highest bid at its own price: %+v %v %v", got, ok, err)
	}
}

func TestClearFiltersAndNoFill(t *testing.T) {
	req := Request{Currency: "USD", Floor: 100}
	bids := []Bid{{"a", "1", "EUR", 900}, {"a", "2", "USD", 99}, {"", "3", "USD", 900}, {"a", "", "USD", 900}, {"a", "4", "USD", -1}}
	if _, ok, err := Clear(req, bids); ok || err != nil {
		t.Fatalf("expected no fill: %v %v", ok, err)
	}
	got, ok, err := Clear(req, append(bids, Bid{"b", "5", "USD", 100}))
	if err != nil || !ok || got.BidID != "5" {
		t.Fatalf("floor equality must qualify: %+v %v %v", got, ok, err)
	}
}

func TestClearTieIsOrderIndependent(t *testing.T) {
	a, b := Bid{"a", "2", "USD", 200}, Bid{"b", "1", "USD", 200}
	for _, bids := range [][]Bid{{a, b}, {b, a}} {
		got, ok, err := Clear(Request{"USD", 0}, bids)
		if err != nil || !ok || got != a {
			t.Fatalf("expected stable winner: %+v %v %v", got, ok, err)
		}
	}
}

func TestClearRejectsDuplicateIdentity(t *testing.T) {
	a := Bid{"a", "1", "USD", 200}
	if _, ok, err := Clear(Request{"USD", 0}, []Bid{a, a}); ok || err == nil {
		t.Fatal("duplicate identity must fail closed")
	}
}

func TestClearRejectsInvalidRequest(t *testing.T) {
	for _, req := range []Request{{"", 0}, {"usd", 0}, {"USD", -1}} {
		if _, ok, err := Clear(req, nil); ok || err == nil {
			t.Fatalf("invalid request accepted: %+v", req)
		}
	}
}
