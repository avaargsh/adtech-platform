package main

import "strings"

// Historical lookups name an immutable runtime manifest, not a snapshot or
// generation. Reject invalid syntax before opening a database connection.
func validHistoricalVersion(version string) bool {
	const prefix = "runtime-sha256:"
	if !strings.HasPrefix(version, prefix) || len(version) != len(prefix)+64 {
		return false
	}
	for _, c := range version[len(prefix):] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
