// Package rtbprice converts decimal wire CPM to integer micro-CPM without floats.
package rtbprice

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// ParseCPM accepts nonnegative plain decimal numbers with at most six fractional
// digits. Exponents and extra precision are deliberately rejected, not rounded.
// Input is the raw JSON numeric token; quoted numbers are rejected.
// Zero is valid for a floor; the auction engine rejects zero bids.
func ParseCPM(n json.RawMessage) (int64, error) {
	invalid := errors.New("unsupported or invalid CPM decimal")
	// Bound work before allocating or parsing untrusted input.
	if len(n) == 0 || len(n) > 20 {
		return 0, invalid
	}
	whole, frac, hasDot := strings.Cut(string(n), ".")
	if whole == "" || (len(whole) > 1 && whole[0] == '0') || (hasDot && len(frac) == 0) || len(frac) > 6 {
		return 0, invalid
	}
	for _, part := range []string{whole, frac} {
		for _, c := range part {
			if c < '0' || c > '9' {
				return 0, invalid
			}
		}
	}
	v, err := strconv.ParseInt(whole+frac+strings.Repeat("0", 6-len(frac)), 10, 64)
	if err != nil {
		return 0, errors.New("CPM exceeds int64 micro-unit range")
	}
	return v, nil
}
