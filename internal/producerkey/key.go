// Package producerkey defines the wire identity shared by the impression
// ingress and the synthetic runtime manifest compiler.
package producerkey

// Valid reports whether id fits X-Adtech-Key-ID. These are ASCII identifiers,
// not secrets; the contract is 1–64 letters, digits, hyphens or underscores.
func Valid(id string) bool {
	if len(id) < 1 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
