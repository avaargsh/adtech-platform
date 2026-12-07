package bidpolicy

import (
	"math"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func TestProposeScoresUsesConservativeBasisPointQuantization(t *testing.T) {
	scores := predict.Scores{CTR: 0.125, CVR: 0.4, Joint: 0.05}
	got, err := ProposeScores(scores, 1_000_000_000, 60_000_000, 60_000_000, 1)
	want := Decision{ExpectedValueNano: 50_000_000, BidMicroCPM: 50_000_000, Reason: Eligible}
	if err != nil || got != want {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
}

func TestProposeScoresRoundsEachProbabilityDown(t *testing.T) {
	scores := predict.Scores{CTR: 0.33339, CVR: 0.5, Joint: 0.33339 * 0.5}
	got, err := ProposeScores(scores, 1_000_000_000, 1_000_000_000, 1_000_000_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExpectedValueNano != 166_650_000 {
		t.Fatalf("expected conservative value 166650000, got %+v", got)
	}
}

func TestProposeScoresRejectsInvalidOrInconsistentScores(t *testing.T) {
	valid := predict.Scores{CTR: 0.5, CVR: 0.25, Joint: 0.125}
	for name, scores := range map[string]predict.Scores{
		"negative ctr": {CTR: -0.1, CVR: 0.25, Joint: -0.025},
		"ctr over one": {CTR: 1.1, CVR: 0.25, Joint: 0.275},
		"nan": {CTR: math.NaN(), CVR: 0.25, Joint: math.NaN()},
		"infinite": {CTR: math.Inf(1), CVR: 0.25, Joint: math.Inf(1)},
		"wrong joint": {CTR: 0.5, CVR: 0.25, Joint: 0.2},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := ProposeScores(scores, 100, 100, 100, 0); err == nil || got != (Decision{}) {
				t.Fatalf("invalid scores accepted: %+v", got)
			}
		})
	}
	if _, err := ProposeScores(valid, 0, 100, 100, 0); err == nil {
		t.Fatal("invalid value accepted")
	}
}

func TestProposeScoresRetainsPolicyGates(t *testing.T) {
	scores := predict.Scores{CTR: 0.5, CVR: 0.5, Joint: 0.25}
	got, err := ProposeScores(scores, 1_000_000_000, 100_000_000, 200_000_000, 100_000_001)
	if err != nil || got.Reason != BelowFloor || got.BidMicroCPM != 0 {
		t.Fatalf("floor gate bypassed: %+v %v", got, err)
	}
	got, err = ProposeScores(scores, 1_000_000_000, 100_000_000, 20_000_000, 1)
	if err != nil || got.Reason != InsufficientBudget || got.BidMicroCPM != 0 {
		t.Fatalf("budget gate bypassed: %+v %v", got, err)
	}
}
