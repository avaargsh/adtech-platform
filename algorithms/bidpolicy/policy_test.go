package bidpolicy

import "testing"

func TestProposal(t *testing.T) {
	base := Input{CTRBPS: 1000, CVRBPS: 2000, ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: 30_000_000, RemainingNano: 30_000_000, FloorMicroCPM: 1}
	for _, tc := range []struct {
		name   string
		change func(*Input)
		want   Decision
	}{
		{"expected value", func(*Input) {}, Decision{20_000_000, 20_000_000, Eligible}},
		{"cap", func(i *Input) { i.MaxBidMicroCPM = 10_000_000 }, Decision{20_000_000, 10_000_000, Eligible}},
		{"exact budget and floor", func(i *Input) { i.RemainingNano = 20_000_000; i.FloorMicroCPM = 20_000_000 }, Decision{20_000_000, 20_000_000, Eligible}},
		{"budget blocked", func(i *Input) { i.RemainingNano = 19_999_999 }, Decision{20_000_000, 0, InsufficientBudget}},
		{"below floor", func(i *Input) { i.FloorMicroCPM = 20_000_001 }, Decision{20_000_000, 0, BelowFloor}},
		{"zero probability", func(i *Input) { i.CTRBPS = 0 }, Decision{0, 0, ZeroValue}},
		{"fraction rounds down", func(i *Input) { i.CTRBPS = 3333; i.CVRBPS = 3333; i.ConversionValueNano = 10 }, Decision{1, 1, Eligible}},
		{"maximal value", func(i *Input) {
			i.CTRBPS = 10000
			i.CVRBPS = 10000
			i.ConversionValueNano = MaxValueNano
			i.MaxBidMicroCPM = MaxValueNano
			i.RemainingNano = MaxValueNano
		}, Decision{MaxValueNano, MaxValueNano, Eligible}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := base
			tc.change(&i)
			got, err := Propose(i)
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestInvalidInput(t *testing.T) {
	base := Input{CTRBPS: 1000, CVRBPS: 2000, ConversionValueNano: 1, MaxBidMicroCPM: 1, RemainingNano: 1}
	for _, change := range []func(*Input){
		func(i *Input) { i.CTRBPS = -1 }, func(i *Input) { i.CVRBPS = 10001 },
		func(i *Input) { i.ConversionValueNano = 0 }, func(i *Input) { i.ConversionValueNano = MaxValueNano + 1 },
		func(i *Input) { i.MaxBidMicroCPM = 0 }, func(i *Input) { i.MaxBidMicroCPM = MaxValueNano + 1 },
		func(i *Input) { i.RemainingNano = -1 }, func(i *Input) { i.FloorMicroCPM = -1 },
	} {
		i := base
		change(&i)
		if got, err := Propose(i); err == nil || got != (Decision{}) {
			t.Fatalf("invalid input accepted: %+v", i)
		}
	}
}
