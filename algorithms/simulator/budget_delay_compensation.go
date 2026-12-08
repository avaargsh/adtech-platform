package simulator

import "github.com/avaargsh/adtech-platform/internal/auction"

const (
	BudgetDelayCompensationVersion          = "observed-prefix-target/v1"
	BudgetAlignedFeedbackPaced     Strategy = "budget-aligned-feedback-paced-v1"
)

// DelayCompensationAssessment is an offline efficiency audit. Unlike the
// stability audit it does not require fewer weight changes: the delayed
// reference may be saturated at 1x and rarely update. Both controllers keep
// the same validated window and maximum step.
type DelayCompensationAssessment struct {
	DelayedAttained99Percent           bool `json:"delayed_attained_99_percent"`
	AlignedAttained99Percent           bool `json:"aligned_attained_99_percent"`
	ZeroLagAttained99Percent           bool `json:"zero_lag_attained_99_percent"`
	ComparableToDelayed                bool `json:"comparable_to_delayed"`
	ImprovesDelayedConversions         bool `json:"improves_delayed_conversions"`
	ComparableToZeroLag                bool `json:"comparable_to_zero_lag"`
	Retains95PercentZeroLagConversions bool `json:"retains_95_percent_zero_lag_conversions"`
	Passed                             bool `json:"passed"`
}

type BudgetDelayCompensation struct {
	Version          string                      `json:"version"`
	Aligned          StressFeedbackResult        `json:"aligned"`
	ZeroLagSummary   Summary                     `json:"zero_lag_summary"`
	AlignedVsDelayed SpendComparison             `json:"aligned_vs_delayed"`
	AlignedVsZeroLag SpendComparison             `json:"aligned_vs_zero_lag"`
	Assessment       DelayCompensationAssessment `json:"assessment"`
}

// Compare the measured spend to the target for the SAME observed prefix.
// The missing interval is unknown, not zero spend. We neither impute
// actual unobserved charges nor move the authoritative admission cap.
// Controller update cadence is still the current request index.
func summarizeAlignedFeedback(cfg Config, scenario []fixture, values []auction.Price, market []ConditionalMarketGroup, base int64, delay int, bounded BudgetStableConfig) (StressFeedbackResult, error) {
	if err := bounded.validate(); err != nil {
		return StressFeedbackResult{}, err
	}
	current := base
	return summarizeStressFeedback(cfg, scenario, values, market, base, delay, BudgetAlignedFeedbackPaced, func(prior, _, observed int64) int64 {
		through := max(0, int(prior)-delay)
		target := prefixBudget(cfg.BudgetNano, through, cfg.Requests)
		current = stableWeight(base, bounded, prior, target, observed, current)
		return current
	})
}

func assessDelayCompensation(delayed, aligned, zeroLag BudgetFeedbackResult) (DelayCompensationAssessment, SpendComparison, SpendComparison) {
	ds, as, zs := delayed.Result.Summary, aligned.Result.Summary, zeroLag.Result.Summary
	cd := compareSpendAgainst(BudgetStableFeedbackPaced, ds, as)
	cz := compareSpendAgainst(BudgetStableFeedbackPaced, zs, as)
	out := DelayCompensationAssessment{
		DelayedAttained99Percent:           delayed.Attained99Percent,
		AlignedAttained99Percent:           aligned.Attained99Percent,
		ZeroLagAttained99Percent:           zeroLag.Attained99Percent,
		ComparableToDelayed:                cd.Comparable,
		ImprovesDelayedConversions:         cd.Comparable && as.Conversions > ds.Conversions,
		ComparableToZeroLag:                cz.Comparable,
		Retains95PercentZeroLagConversions: cz.Comparable && as.Conversions >= zs.Conversions-zs.Conversions/20,
	}
	out.Passed = out.DelayedAttained99Percent && out.AlignedAttained99Percent && out.ZeroLagAttained99Percent &&
		out.ComparableToDelayed && out.ImprovesDelayedConversions && out.ComparableToZeroLag && out.Retains95PercentZeroLagConversions
	return out, cd, cz
}

func evaluateDelayCompensation(cfg Config, scenario []fixture, values []auction.Price, market []ConditionalMarketGroup, base int64, delay int, bounded BudgetStableConfig, delayed StressFeedbackResult) (*BudgetDelayCompensation, error) {
	aligned, err := summarizeAlignedFeedback(cfg, scenario, values, market, base, delay, bounded)
	if err != nil {
		return nil, err
	}
	// The no-delay reference uses the same transformed traffic, scores,
	// market and frozen config. It must not silently use ordinary traffic
	// in a combined price-and-delay experiment.
	zeroLag, err := summarizeStableBudgetFeedback(cfg, scenario, market, values, base, bounded)
	if err != nil {
		return nil, err
	}
	assessment, vsDelayed, vsZeroLag := assessDelayCompensation(delayed.Feedback, aligned.Feedback, zeroLag)
	return &BudgetDelayCompensation{Version: BudgetDelayCompensationVersion, Aligned: aligned,
		ZeroLagSummary: zeroLag.Result.Summary, AlignedVsDelayed: vsDelayed, AlignedVsZeroLag: vsZeroLag, Assessment: assessment}, nil
}
