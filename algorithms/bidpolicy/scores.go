package bidpolicy

import (
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

// ProposeScores converts validated model probabilities to basis points using
// downward quantization, then applies the same offline budget and auction gates.
// CVR is conditional on click; Joint must equal CTR*CVR within floating tolerance.
func ProposeScores(scores predict.Scores, conversionValueNano, maxBidMicroCPM, remainingNano, floorMicroCPM int64) (Decision, error) {
	return ProposeScoresWithShading(scores, conversionValueNano, maxBidMicroCPM, remainingNano, floorMicroCPM, probabilityScale)
}

// ProposeScoresWithShading is the model-score entry point for offline bid
// experiments. Callers should supply validation-calibrated probabilities when
// the model pipeline has produced them; this function does not fit calibration.
func ProposeScoresWithShading(scores predict.Scores, conversionValueNano, maxBidMicroCPM, remainingNano, floorMicroCPM, shadingBPS int64) (Decision, error) {
	for _, p := range []float64{scores.CTR, scores.CVR, scores.Joint} {
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			return Decision{}, fmt.Errorf("invalid model probability")
		}
	}
	if math.Abs(scores.Joint-scores.CTR*scores.CVR) > 1e-12 {
		return Decision{}, fmt.Errorf("inconsistent joint conversion probability")
	}
	ctrBPS := int64(math.Floor(scores.CTR * float64(probabilityScale)))
	cvrBPS := int64(math.Floor(scores.CVR * float64(probabilityScale)))
	return ProposeWithShading(Input{
		CTRBPS: ctrBPS, CVRBPS: cvrBPS, ConversionValueNano: conversionValueNano,
		MaxBidMicroCPM: maxBidMicroCPM, RemainingNano: remainingNano, FloorMicroCPM: floorMicroCPM,
	}, shadingBPS)
}
