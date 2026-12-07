package budget

import (
	"math"
	"testing"
)

func TestReserveAtLimit(t *testing.T) {
	original := Balance{Limit: 100, Reserved: 20, Consumed: 30}
	got, err := Reserve(original, 50)
	if err != nil || got != (Balance{Limit: 100, Reserved: 70, Consumed: 30}) {
		t.Fatalf("reserve: %+v, %v", got, err)
	}
}

func TestReserveRejectsInvalidOrOverBudget(t *testing.T) {
	for _, tc := range []struct {
		b Balance
		n int64
	}{
		{Balance{Limit: 100, Reserved: 20, Consumed: 30}, 51},
		{Balance{Limit: 100}, 0}, {Balance{Limit: 100}, -1},
		{Balance{Limit: math.MaxInt64, Reserved: math.MaxInt64}, 1},
		{Balance{Limit: math.MaxInt64, Reserved: math.MaxInt64, Consumed: 1}, 1},
		{Balance{Limit: 100, Reserved: -1}, 1},
	} {
		got, err := Reserve(tc.b, tc.n)
		if err == nil || got != tc.b {
			t.Fatalf("invalid reservation changed balance: %+v, %v", got, err)
		}
	}
}

func TestConsumeAndRelease(t *testing.T) {
	b := Balance{Limit: 100, Reserved: 70, Consumed: 30}
	r := Reservation{Amount: 50, State: Reserved}
	got, next, err := Resolve(b, r, Consumed)
	if err != nil || got != (Balance{Limit: 100, Reserved: 20, Consumed: 80}) || next.State != Consumed {
		t.Fatalf("consume: %+v %+v %v", got, next, err)
	}
	got, next, err = Resolve(b, r, Released)
	if err != nil || got != (Balance{Limit: 100, Reserved: 20, Consumed: 30}) || next.State != Released {
		t.Fatalf("release: %+v %+v %v", got, next, err)
	}
}

func TestTerminalReplayAndConflict(t *testing.T) {
	for _, state := range []State{Consumed, Released} {
		b := Balance{Limit: 100, Reserved: 20, Consumed: 30}
		r := Reservation{Amount: 50, State: state}
		got, next, err := Resolve(b, r, state)
		if err != nil || got != b || next != r {
			t.Fatalf("retry: %+v %+v %v", got, next, err)
		}
		other := Released
		if state == Released {
			other = Consumed
		}
		got, next, err = Resolve(b, r, other)
		if err == nil || got != b || next != r {
			t.Fatalf("conflict: %+v %+v %v", got, next, err)
		}
	}
}

func TestResolveRejectsInvalidTransition(t *testing.T) {
	b := Balance{Limit: 100, Reserved: 20, Consumed: 30}
	for _, tc := range []struct {
		r      Reservation
		target State
	}{
		{Reservation{Amount: 21, State: Reserved}, Consumed},
		{Reservation{Amount: 0, State: Reserved}, Released},
		{Reservation{Amount: 1, State: Reserved}, Reserved},
		{Reservation{Amount: 1, State: State(99)}, Consumed},
	} {
		got, next, err := Resolve(b, tc.r, tc.target)
		if err == nil || got != b || next != tc.r {
			t.Fatalf("invalid transition: %+v %+v %v", got, next, err)
		}
	}
}
