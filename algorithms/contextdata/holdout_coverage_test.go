package contextdata

import (
	"strings"
	"testing"
)

func TestValidateRequiresObservedClassCoverageInEveryHoldout(t *testing.T) {
	for _, splitIndex := range []int{1, 2} {
		for _, mode := range []string{"no-clicks", "all-clicks", "no-conversions", "all-conversions"} {
			ds, err := Generate(DefaultConfig())
			if err != nil {
				t.Fatal(err)
			}
			holdout := &ds.Splits[splitIndex]
			t.Run(holdout.Name+"/"+mode, func(t *testing.T) {
				if err := Validate(ds); err != nil {
					t.Fatalf("unmodified dataset rejected: %v", err)
				}
				holdout.Clicks, holdout.Conversions = 0, 0
				for i := range holdout.Rows {
					row := &holdout.Rows[i]
					switch mode {
					case "no-clicks":
						row.Click = false
					case "all-clicks":
						row.Click = true
					}
					row.Conversion = row.Click && (mode == "all-conversions" || (mode == "all-clicks" && i%2 == 0))
					row.ConversionGivenClick = nil
					if row.Click {
						holdout.Clicks++
						conversion := row.Conversion
						row.ConversionGivenClick = &conversion
					}
					if row.Conversion {
						holdout.Conversions++
					}
				}
				// Counts and row labels are consistent: reject insufficient coverage,
				// not an unrelated mismatch in the supplied summary.
				if err := Validate(ds); err == nil || !strings.Contains(err.Error(), "split "+holdout.Name+" lacks both CTR or conditional CVR classes") {
					t.Fatalf("expected %s coverage rejection, got %v", holdout.Name, err)
				}
			})
		}
	}
}
