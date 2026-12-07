package simulator

import "math/rand/v2"

// ObservableContext comprises only pre-auction synthetic features.
type ObservableContext struct {
	Placement string `json:"placement"`
	Device    string `json:"device"`
}

var placements = [...]string{"banner", "native", "video"}
var devices = [...]string{"mobile", "desktop"}

func (c ObservableContext) group() int {
	for i, p := range placements {
		for j, d := range devices {
			if c.Placement == p && c.Device == d {
				return i*len(devices) + j
			}
		}
	}
	return -1
}

// addContext augments v1 floors and market draws using a separately versioned
// stream. Probabilities and latent responses are generated before any policy;
// the intentionally strong signal is not calibrated to real traffic.
func addContext(seed uint64, scenario []fixture) {
	rng := rand.New(rand.NewPCG(seed, 0x72627473696d7632))
	for i := range scenario {
		p, d := rng.IntN(len(placements)), rng.IntN(len(devices))
		f := &scenario[i]
		f.Traffic.Context = &ObservableContext{Placement: placements[p], Device: devices[d]}
		f.Traffic.PCTRBPS = int64([...]int{300, 1100, 2700}[p] + 400*d + rng.IntN(201) - 100)
		f.Traffic.PCVRBPS = int64([...]int{250, 1400, 3500}[p] + 500*d + rng.IntN(301) - 150)
		f.Click = int64(rng.IntN(int(probabilityScale))) < f.Traffic.PCTRBPS
		conversionDraw := int64(rng.IntN(int(probabilityScale)))
		f.Conversion = f.Click && conversionDraw < f.Traffic.PCVRBPS
	}
}
