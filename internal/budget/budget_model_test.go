// Package budget defines pure budget transition rules, not a storage authority.
package budget

import "errors"

var (
	ErrInvalid      = errors.New("invalid budget or reservation")
	ErrInsufficient = errors.New("insufficient budget")
	ErrConflict     = errors.New("conflicting terminal transition")
)

// Balance uses nonnegative integer accounting units of one currency and scale.
// The caller must enforce that identity, currency and scale agree, and lock
// authoritative rows within one transaction. No CPM conversion occurs here.
type Balance struct{ Limit, Reserved, Consumed int64 }

type State uint8

const (
	Reserved State = iota + 1
	Consumed
	Released
)

type Reservation struct {
	Amount int64
	State  State
}

func (b Balance) valid() bool {
	return b.Limit >= 0 && b.Consumed >= 0 && b.Consumed <= b.Limit && b.Reserved >= 0 && b.Reserved <= b.Limit-b.Consumed
}

// Reserve checks capacity without overflowing. It does not deduplicate requests;
// the caller must insert a uniquely identified reservation atomically.
func Reserve(b Balance, amount int64) (Balance, error) {
	if !b.valid() || amount <= 0 {
		return b, ErrInvalid
	}
	if amount > b.Limit-b.Consumed-b.Reserved {
		return b, ErrInsufficient
	}
	b.Reserved += amount
	return b, nil
}

// Resolve moves one authoritative reservation to a terminal state. A replay of
// that same terminal state is a no-op; identity and payload replay validation
// remain the caller's responsibility. No billable event is verified here.
func Resolve(b Balance, r Reservation, target State) (Balance, Reservation, error) {
	if !b.valid() || r.Amount <= 0 || (target != Consumed && target != Released) {
		return b, r, ErrInvalid
	}
	switch r.State {
	case Consumed, Released:
		if r.State == target {
			return b, r, nil
		}
		return b, r, ErrConflict
	case Reserved:
		if r.Amount > b.Reserved {
			return b, r, ErrInvalid
		}
	default:
		return b, r, ErrInvalid
	}
	b.Reserved -= r.Amount
	if target == Consumed {
		b.Consumed += r.Amount
	}
	r.State = target
	return b, r, nil
}
