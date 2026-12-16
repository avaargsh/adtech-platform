package main

import (
	"strings"
	"testing"
)

func TestHistoricalVersionSyntax(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"runtime-sha256:" + digest, true},
		{"runtime-sha256:" + strings.Repeat("0", 64), true},
		{"sha256:" + digest, false},
		{"runtime-sha256:" + strings.Repeat("A", 64), false},
		{"runtime-sha256:" + digest[:63], false},
		{"runtime-sha256:" + digest + "a", false},
		{"runtime-sha256:" + strings.Repeat("g", 64), false},
		{"", false},
		{" runtime-sha256:" + digest, false},
		{"runtime-sha256:" + digest + "\n", false},
	} {
		if got := validHistoricalVersion(tc.value); got != tc.want {
			t.Errorf("%q: got %v want %v", tc.value, got, tc.want)
		}
	}
}
