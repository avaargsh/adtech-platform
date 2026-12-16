package gateway

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// decodeIdentity rejects malformed Unicode before Go's JSON decoder can
// replace it with U+FFFD and alias a different transaction key. Legitimate
// replacement characters and well-formed surrogate pairs remain supported.
func decodeIdentity(raw json.RawMessage) (string, bool) {
	var id string
	if !utf8.Valid(raw) || json.Unmarshal(raw, &id) != nil || !validID(id) {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) {
			return "", false
		}
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return "", false
		}
		code, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return "", false
		}
		i += 4
		if code >= 0xdc00 && code <= 0xdfff {
			return "", false
		}
		if code >= 0xd800 && code <= 0xdbff {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return "", false
			}
			low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return "", false
			}
			i += 6
		}
	}
	return id, true
}
