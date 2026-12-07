package contextdata

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDeterministicIndependentSplits(t *testing.T) {
	cfg := DefaultConfig()
	a, err := Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate(cfg)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("non-deterministic generation", err)
	}
	cfg.TestSeed++
	c, err := Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Splits[:2], c.Splits[:2]) || reflect.DeepEqual(a.Splits[2], c.Splits[2]) {
		t.Fatal("holdout seed did not isolate the holdout")
	}
	seen := map[string]bool{}
	for i, split := range a.Splits {
		if split.Name != []string{"train", "validation", "test"}[i] || len(split.Rows) != []int{cfg.TrainRows, cfg.ValidationRows, cfg.TestRows}[i] {
			t.Fatal("unexpected split", split.Name)
		}
		var clicks, conversions int
		for _, row := range split.Rows {
			if seen[row.ID] {
				t.Fatal("duplicate row identity")
			}
			seen[row.ID] = true
			if row.Click {
				clicks++
				if row.ConversionGivenClick == nil || *row.ConversionGivenClick != row.Conversion {
					t.Fatal("invalid conditional label")
				}
			} else if row.ConversionGivenClick != nil || row.Conversion {
				t.Fatal("unobserved CVR or impossible conversion")
			}
			if row.Conversion {
				conversions++
			}
		}
		if clicks != split.Clicks || conversions != split.Conversions || conversions == 0 || conversions == clicks || clicks == len(split.Rows) {
			t.Fatal("label coverage or summary invalid")
		}
	}
}

func TestObservableSignalAndFeatureBoundary(t *testing.T) {
	ds, err := Generate(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var high, low, highClick, lowClick int
	for _, r := range ds.Splits[0].Rows {
		if r.Placement == "feed" {
			high++
			if r.Click {
				highClick++
			}
		} else {
			low++
			if r.Click {
				lowClick++
			}
		}
	}
	if high == 0 || low == 0 || float64(highClick)/float64(high)-float64(lowClick)/float64(low) < 0.08 {
		t.Fatal("expected controlled placement signal")
	}
	raw, err := json.Marshal(ds.Splits[0].Rows[0])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "device", "placement", "category", "click", "conversion_given_click", "conversion"} {
		if _, ok := fields[key]; !ok {
			t.Fatal("missing field", key)
		}
	}
	if len(fields) != 7 {
		t.Fatal("unexpected feature or oracle leakage", string(raw))
	}
}

func TestInvalidConfig(t *testing.T) {
	for _, change := range []func(*Config){
		func(c *Config) { c.TestSeed = c.TrainSeed },
		func(c *Config) { c.ValidationSeed = c.TrainSeed },
		func(c *Config) { c.TrainRows = 999 },
		func(c *Config) { c.TestRows = 10001 },
	} {
		cfg := DefaultConfig()
		change(&cfg)
		if got, err := Generate(cfg); err == nil || !reflect.DeepEqual(got, Dataset{}) {
			t.Fatal("accepted invalid config")
		}
	}
}
