package bidding

import "testing"

func TestCandidateExactUnitsAndBounds(t *testing.T) {
	base := Input{CTRBPS: 1000, ConditionalCVRBPS: 2000, ValueNano: 1000000000, ShadingBPS: 5000, MaxBidMicroCPM: 100000000, RemainingNano: 100000000, FloorMicroCPM: 1}
	for _, tc := range []struct {
		name   string
		change func(*Input)
		want   int64
	}{
		{"expected value", func(*Input) {}, 10000000},
		{"campaign cap", func(i *Input) { i.MaxBidMicroCPM = 5000000 }, 5000000},
		{"remaining budget", func(i *Input) { i.RemainingNano = 3000000 }, 3000000},
		{"below floor", func(i *Input) { i.FloorMicroCPM = 10000001 }, 0},
		{"floor equality", func(i *Input) { i.FloorMicroCPM = 10000000 }, 10000000},
		{"zero budget", func(i *Input) { i.RemainingNano = 0 }, 0},
		{"zero probability", func(i *Input) { i.CTRBPS = 0 }, 0},
		{"zero shading", func(i *Input) { i.ShadingBPS = 0 }, 0},
		{"round down", func(i *Input) { i.ValueNano = 199; i.FloorMicroCPM = 0 }, 1},
		{"maximum product", func(i *Input) {
			i.ValueNano = 1000000000000
			i.CTRBPS = 10000
			i.ConditionalCVRBPS = 10000
			i.ShadingBPS = 10000
			i.MaxBidMicroCPM = i.ValueNano
			i.RemainingNano = i.ValueNano
		}, 1000000000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.change(&in)
			got, err := Candidate(in)
			if err != nil || got != tc.want {
				t.Fatalf("got %d, %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestInvalidInputsFailClosed(t *testing.T) {
	base := Input{CTRBPS: 1000, ConditionalCVRBPS: 2000, ValueNano: 1000000000, ShadingBPS: 5000, MaxBidMicroCPM: 100000000, RemainingNano: 100000000, FloorMicroCPM: 1}
	for _, change := range []func(*Input){
		func(i *Input) { i.CTRBPS = -1 },
		func(i *Input) { i.ConditionalCVRBPS = 10001 },
		func(i *Input) { i.ShadingBPS = 10001 },
		func(i *Input) { i.ValueNano = 1000000000001 },
		func(i *Input) { i.ValueNano = 0 },
		func(i *Input) { i.MaxBidMicroCPM = -1 },
		func(i *Input) { i.RemainingNano = -1 },
		func(i *Input) { i.FloorMicroCPM = -1 },
	} {
		in := base
		change(&in)
		if got, err := Candidate(in); err == nil || got != 0 {
			t.Fatalf("invalid input accepted: %+v", in)
		}
	}
}
