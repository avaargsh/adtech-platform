package demoview

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestBudgetAccountExactAmounts(t *testing.T) {
	a, err := budgetAccount("campaign", "USD", math.MaxInt64, 101, 202)
	if err != nil {
		t.Fatal(err)
	}
	if a.AvailableNano != "9223372036854775504" {
		t.Fatalf("available: %s", a.AvailableNano)
	}
	b, err := json.Marshal(a)
	if err != nil || !strings.Contains(string(b), `"limit_nano":"9223372036854775807"`) {
		t.Fatalf("unsafe JSON amount: %s (%v)", b, err)
	}
}

func TestBudgetAccountRejectsInconsistentData(t *testing.T) {
	for _, c := range []struct{ limit, reserved, consumed int64 }{{-1, 0, 0}, {10, -1, 0}, {10, 0, -1}, {10, 6, 5}, {math.MaxInt64, math.MaxInt64, 1}} {
		if _, err := budgetAccount("campaign", "USD", c.limit, c.reserved, c.consumed); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestBudgetAccountZero(t *testing.T) {
	a, err := budgetAccount("campaign", "USD", 0, 0, 0)
	if err != nil || a.AvailableNano != "0" {
		t.Fatalf("zero: %+v %v", a, err)
	}
}
