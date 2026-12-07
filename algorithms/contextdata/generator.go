// Package contextdata generates synthetic observed impressions for model tests.
// It is not an auction log and has no delivery or billing authority.
package contextdata

import (
	"fmt"
	"math/rand/v2"
)

const Version = "ad-context/v1"

type Config struct {
	TrainSeed      uint64 `json:"train_seed"`
	ValidationSeed uint64 `json:"validation_seed"`
	TestSeed       uint64 `json:"test_seed"`
	TrainRows      int    `json:"train_rows"`
	ValidationRows int    `json:"validation_rows"`
	TestRows       int    `json:"test_rows"`
}

func DefaultConfig() Config {
	return Config{TrainSeed: 42, ValidationSeed: 43, TestSeed: 44, TrainRows: 6000, ValidationRows: 2000, TestRows: 2000}
}

type Row struct {
	ID                   string `json:"id"`
	Device               string `json:"device"`
	Placement            string `json:"placement"`
	Category             string `json:"category"`
	Click                bool   `json:"click"`
	ConversionGivenClick *bool  `json:"conversion_given_click"`
	Conversion           bool   `json:"conversion"`
}

type Split struct {
	Name        string `json:"name"`
	Seed        uint64 `json:"seed"`
	Rows        []Row  `json:"rows"`
	Clicks      int    `json:"clicks"`
	Conversions int    `json:"conversions"`
}

type Dataset struct {
	Version string  `json:"version"`
	Config  Config  `json:"config"`
	Splits  []Split `json:"splits"`
}

// Generate uses separate deterministic streams with distinct seeds. Every row
// is a synthetic observed impression, independent of auction selection. The
// deliberately strong response signal is for plumbing tests, not realism.
func Generate(cfg Config) (Dataset, error) {
	if cfg.TrainSeed == cfg.ValidationSeed || cfg.TrainSeed == cfg.TestSeed || cfg.ValidationSeed == cfg.TestSeed {
		return Dataset{}, fmt.Errorf("split seeds must be distinct")
	}
	counts := []int{cfg.TrainRows, cfg.ValidationRows, cfg.TestRows}
	for _, n := range counts {
		if n < 1000 || n > 10000 {
			return Dataset{}, fmt.Errorf("each split must contain 1000 to 10000 rows")
		}
	}
	seeds := []uint64{cfg.TrainSeed, cfg.ValidationSeed, cfg.TestSeed}
	ds := Dataset{Version: Version, Config: cfg}
	for i, name := range []string{"train", "validation", "test"} {
		s := generateSplit(name, seeds[i], counts[i])
		if s.Clicks == 0 || s.Clicks == len(s.Rows) || s.Conversions == 0 || s.Conversions == s.Clicks {
			return Dataset{}, fmt.Errorf("split %s lacks both classes for CTR or conditional CVR", name)
		}
		ds.Splits = append(ds.Splits, s)
	}
	return ds, nil
}

func generateSplit(name string, seed uint64, n int) Split {
	rng := rand.New(rand.NewPCG(seed, 0x6164636f6e746578))
	s := Split{Name: name, Seed: seed, Rows: make([]Row, 0, n)}
	for i := 0; i < n; i++ {
		r := Row{
			ID:        fmt.Sprintf("%s-%d-%06d", name, seed, i+1),
			Device:    []string{"desktop", "mobile"}[rng.IntN(2)],
			Placement: []string{"banner", "feed"}[rng.IntN(2)],
			Category:  []string{"apparel", "electronics", "grocery"}[rng.IntN(3)],
		}
		ctr, cvr := 500, 1000 // basis points; never exported as features
		if r.Placement == "feed" {
			ctr += 1800
		}
		if r.Device == "mobile" {
			ctr += 400
		}
		switch r.Category {
		case "electronics":
			cvr += 2000
		case "grocery":
			cvr += 3500
		}
		r.Click = rng.IntN(10000) < ctr
		conversionDraw := rng.IntN(10000)
		if r.Click {
			s.Clicks++
			r.Conversion = conversionDraw < cvr
			v := r.Conversion
			r.ConversionGivenClick = &v
			if r.Conversion {
				s.Conversions++
			}
		}
		s.Rows = append(s.Rows, r)
	}
	return s
}
