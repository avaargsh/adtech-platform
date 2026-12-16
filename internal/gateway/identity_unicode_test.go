package gateway

import (
	"strings"
	"testing"
)

func TestDecodeIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		ok              bool
	}{
		{"ascii", `"a"`, "a", true},
		{"unicode", `"广告-1"`, "广告-1", true},
		{"replacement literal", `"�"`, "�", true},
		{"replacement escaped", `"\ufffd"`, "�", true},
		{"surrogate pair", `"\ud83d\ude00"`, "😀", true},
		{"literal emoji", `"😀"`, "😀", true},
		{"escaped backslash", `"\\ud800"`, `\ud800`, true},
		{"escaped quote", `"a\"b"`, `a"b`, true},
		{"escaped slash", `"a\/b"`, `a/b`, true},
		{"raw bad byte", string([]byte{'"', 0xff, '"'}), "", false},
		{"high alone", `"\ud800"`, "", false},
		{"low alone", `"\udc00"`, "", false},
		{"high then non-low", `"\ud800\u0041"`, "", false},
		{"two highs", `"\ud800\ud800"`, "", false},
		{"high then escaped backslash", `"\ud800\\udc00"`, "", false},
		{"NUL", `"a\u0000b"`, "", false},
		{"null", `null`, "", false},
		{"non-string", `42`, "", false},
		{"empty", `""`, "", false},
		{"bad JSON", `"\u123"`, "", false},
		{"too long", `"` + strings.Repeat("a", 129) + `"`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := decodeIdentity([]byte(tc.raw))
			if got != tc.want || ok != tc.ok {
				t.Fatalf("got %q %v, want %q %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestAuctionDecoderRejectsUnicodeAliases(t *testing.T) {
	for _, id := range []string{`"\ud800"`, `"\udc00"`, string([]byte{'"', 0xff, '"'})} {
		for _, original := range []string{`"a"`, `"i"`} {
			if _, err := decodeRequest(strings.NewReader(strings.Replace(valid, original, id, 1))); err == nil {
				t.Fatalf("accepted malformed identity %q in %s", id, original)
			}
		}
	}
	for _, id := range []string{`"\ufffd"`, `"\ud83d\ude00"`, `"\\ud800"`} {
		if _, err := decodeRequest(strings.NewReader(strings.Replace(valid, `"a"`, id, 1))); err != nil {
			t.Fatalf("rejected legitimate identity %q: %v", id, err)
		}
	}
}
