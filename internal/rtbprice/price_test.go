package rtbprice

import (
	"encoding/json"
	"math"
	"testing"
)

func TestParseCPMExact(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int64
	}{
		{"0", 0}, {"0.000001", 1}, {"0.1", 100000}, {"1.234567", 1234567},
		{"12.3400", 12340000}, {"9223372036854.775807", math.MaxInt64},
	} {
		got, err := ParseCPM(json.RawMessage(tc.input))
		if err != nil || got != tc.want {
			t.Errorf("%s: got %d, %v; want %d", tc.input, got, err, tc.want)
		}
	}
}

func TestParseCPMRejectsUnsupportedOrInvalid(t *testing.T) {
	for _, input := range []string{"", "-1", "-0", "+1", "01", ".1", "1.", "1e0", "1E-6", "1.0000000", "0.0000001", "NaN", "Infinity", "null", "true", `"1"`, " 1", "1 ", "1.2.3", "1.a", "a.1"} {
		if _, err := ParseCPM(json.RawMessage(input)); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestParseCPMRejectsOverflow(t *testing.T) {
	for _, input := range []string{"9223372036854.775808", "9223372036855", "999999999999999999999999"} {
		if _, err := ParseCPM(json.RawMessage(input)); err == nil {
			t.Errorf("accepted overflow %q", input)
		}
	}
}

func TestParseCPMFromJSON(t *testing.T) {
	var wire struct {
		Price json.RawMessage `json:"price"`
	}
	if err := json.Unmarshal([]byte(`{"price":0.100001}`), &wire); err != nil {
		t.Fatal(err)
	}
	if got, err := ParseCPM(wire.Price); err != nil || got != 100001 {
		t.Fatalf("got %d, %v", got, err)
	}
}
