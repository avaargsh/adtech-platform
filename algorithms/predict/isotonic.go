package predict

import (
	"fmt"
	"math"
	"sort"
)

// Fixed clipping avoids exact-zero/one calibration predictions on unseen
// labels; this contract is not tuned on selection or evaluation scenarios.
const isotonicEpsilon = 1e-6

type IsotonicBin struct {
	Upper       float64 `json:"upper"`
	Probability float64 `json:"probability"`
	N           int     `json:"n"`
}

type Isotonic []IsotonicBin

// fitIsotonic implements weighted pool-adjacent-violators. Equal predictions
// are grouped before pooling so tie order cannot change the fitted mapping.
func fitIsotonic(p []float64, y []bool) (Isotonic, error) {
	if _, err := metrics(p, y); err != nil {
		return nil, fmt.Errorf("isotonic labels: %w", err)
	}
	type sample struct {
		p float64
		y bool
	}
	samples := make([]sample, len(p))
	for i, v := range p {
		samples[i] = sample{v, y[i]}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].p < samples[j].p })
	type block struct {
		upper  float64
		n, pos int
	}
	var blocks []block
	for i := 0; i < len(samples); {
		j := i
		b := block{upper: samples[i].p}
		for j < len(samples) && samples[j].p == samples[i].p {
			b.n++
			if samples[j].y {
				b.pos++
			}
			j++
		}
		blocks = append(blocks, b)
		for len(blocks) > 1 {
			n := len(blocks)
			left, right := blocks[n-2], blocks[n-1]
			if float64(left.pos)/float64(left.n) <= float64(right.pos)/float64(right.n) {
				break
			}
			blocks[n-2] = block{upper: right.upper, n: left.n + right.n, pos: left.pos + right.pos}
			blocks = blocks[:n-1]
		}
		i = j
	}
	out := make(Isotonic, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, IsotonicBin{Upper: b.upper, Probability: math.Max(isotonicEpsilon, math.Min(1-isotonicEpsilon, float64(b.pos)/float64(b.n))), N: b.n})
	}
	return out, nil
}

// apply uses the first block whose upper endpoint covers p, and extends the
// endpoint blocks outside the fitted range. Only fitted internal maps are used.
func (m Isotonic) apply(p float64) float64 {
	i := sort.Search(len(m), func(i int) bool { return m[i].Upper >= p })
	if i == len(m) {
		i--
	}
	return m[i].Probability
}
