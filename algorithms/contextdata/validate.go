package contextdata

import "fmt"

// Validate checks the structural and observed-label contract of an imported
// dataset before model fitting. It does not authenticate the source or prove
// independent sampling, and it does not claim predictive utility.
func Validate(ds Dataset) error {
	if ds.Version != Version || len(ds.Splits) != 3 {
		return fmt.Errorf("invalid context dataset version or splits")
	}
	c := ds.Config
	if c.TrainSeed == c.ValidationSeed || c.TrainSeed == c.TestSeed || c.ValidationSeed == c.TestSeed {
		return fmt.Errorf("split seeds must be distinct")
	}
	seeds := []uint64{c.TrainSeed, c.ValidationSeed, c.TestSeed}
	counts := []int{c.TrainRows, c.ValidationRows, c.TestRows}
	for i, name := range []string{"train", "validation", "test"} {
		s := ds.Splits[i]
		if s.Name != name || s.Seed != seeds[i] || counts[i] < 1000 || counts[i] > 10000 || len(s.Rows) != counts[i] {
			return fmt.Errorf("invalid %s split identity or cardinality", name)
		}
		clicks, conversions := 0, 0
		for j, row := range s.Rows {
			if row.ID != fmt.Sprintf("%s-%d-%06d", name, s.Seed, j+1) {
				return fmt.Errorf("invalid %s row identity at index %d", name, j)
			}
			if (row.Device != "desktop" && row.Device != "mobile") ||
				(row.Placement != "banner" && row.Placement != "feed") ||
				(row.Category != "apparel" && row.Category != "electronics" && row.Category != "grocery") {
				return fmt.Errorf("unknown observable context at %s row %d", name, j)
			}
			if row.Click {
				clicks++
				if row.ConversionGivenClick == nil || *row.ConversionGivenClick != row.Conversion {
					return fmt.Errorf("invalid conditional conversion at %s row %d", name, j)
				}
				if row.Conversion {
					conversions++
				}
			} else if row.ConversionGivenClick != nil || row.Conversion {
				return fmt.Errorf("invalid non-click labels at %s row %d", name, j)
			}
		}
		if clicks != s.Clicks || conversions != s.Conversions {
			return fmt.Errorf("label summary mismatch in %s", name)
		}
		if clicks == 0 || clicks == len(s.Rows) || conversions == 0 || conversions == clicks {
			return fmt.Errorf("split %s lacks both CTR or conditional CVR classes", name)
		}
	}
	return nil
}
