package bidpolicy

import "testing"

func TestProposeWithShading(t *testing.T) {
	in := Input{CTRBPS: 1000, CVRBPS: 2000, ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: 30_000_000, RemainingNano: 30_000_000, FloorMicroCPM: 1}
	got, err := ProposeWithShading(in, 5000)
	want := Decision{ExpectedValueNano: 20_000_000, BidMicroCPM: 10_000_000, Reason: Eligible}
	if err != nil || got != want { t.Fatalf("got %+v, %v; want %+v", got, err, want) }
	for _, shade := range []int64{-1, 10001} {
		if got, err := ProposeWithShading(in, shade); err == nil || got != (Decision{}) {
			t.Fatalf("invalid shading accepted: %d: %+v", shade, got)
		}
	}
}
