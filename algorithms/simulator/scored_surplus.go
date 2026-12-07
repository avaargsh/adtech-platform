package simulator

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const ScoredMarketSurplusExperimentVersion = "scored-market-surplus/v1"
const ScoredMarketSurplusPaced Strategy = "scored-market-surplus-paced-v1"

// PrebidFeatures is the only information delivered to an external scorer.
// No market prices, response labels, request identity or oracle rates.
type PrebidFeatures struct {
	Context       ObservableContext
	FloorMicroCPM auction.Price
}

// ResponseScorer returns quantized CTR and CVR conditional on click.
// Offline callers must freeze the scorer before invoking the experiment.
type ResponseScorer func(PrebidFeatures) (ctrBPS, cvrBPS int64, err error)

func summarizeScoredSurplus(cfg Config, scenario []fixture, market []MarketGroup, score ResponseScorer) (SurplusPolicyResult, error) {
	return summarizeSurplusPolicy(cfg, scenario, ScoredMarketSurplusPaced, func(input Traffic) (SurplusBid, error) {
		group, err := marketGroupForContext(market, input.Context)
		if err != nil {
			return SurplusBid{}, err
		}
		value, err := scoredValue(cfg, input, score)
		if err != nil {
			return SurplusBid{}, err
		}
		return chooseSurplusBidAtFloor(int64(value), group, input.FloorMicroCPM)
	})
}

func scoredValue(cfg Config, input Traffic, score ResponseScorer) (auction.Price, error) {
	if input.Context == nil || input.Context.group() < 0 || input.FloorMicroCPM < 0 {
		return 0, fmt.Errorf("invalid prebid features")
	}
	ctr, cvr, err := score(PrebidFeatures{Context: *input.Context, FloorMicroCPM: input.FloorMicroCPM})
	if err != nil {
		return 0, err
	}
	if ctr < 0 || ctr > probabilityScale || cvr < 0 || cvr > probabilityScale {
		return 0, fmt.Errorf("invalid scored probability")
	}
	return expectedValueBid(cfg.ConversionValueNano, ctr, cvr), nil
}

// RunScoredMarketSurplusExperiment reuses the training-only market, canonical
// first-price clearing and independent synthetic budget/pacing gates. The scorer
// is supplied from the prediction layer to avoid a reverse package dependency.
func RunScoredMarketSurplusExperiment(cfg Config, validationSeed, evaluationSeed uint64, score ResponseScorer) (MarketSurplusExperiment, error) {
	if score == nil {
		return MarketSurplusExperiment{}, fmt.Errorf("missing frozen response scorer")
	}
	return runMarketSurplusExperiment(cfg, validationSeed, evaluationSeed, score)
}
