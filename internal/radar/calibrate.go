package radar

import (
	"errors"
	"math"
	"slices"
)

// HistoricalOutcome is one realized trade/order observation used to calibrate
// empirical base rates and return distributions (never heuristic scores).
type HistoricalOutcome struct {
	Filled      bool
	OutcomeKind string // "target", "stop", or "time" (meaningful when Filled)
	NetRPPM     int64  // realized net R in parts-per-million (1_000_000 = +1.0R)
	HoldMS      int64
	MFERPPM     int64
	MAERPPM     int64
	Features    []float64 // optional numeric predictors known strictly prior to decision
}

// EmpiricalEstimate reports calibrated probabilities, conditional means,
// separate return quantiles, and cost-adjusted expected value.
type EmpiricalEstimate struct {
	SampleSize              int     `json:"sample_size"`
	FilledCount             int     `json:"filled_count"`
	FillProb                float64 `json:"fill_prob"`
	ProbTargetFirst         float64 `json:"prob_target_first"`
	ProbStopFirst           float64 `json:"prob_stop_first"`
	ProbTimeExit            float64 `json:"prob_time_exit"`
	MeanNetRTarget          float64 `json:"mean_net_r_target"`
	MeanNetRStop            float64 `json:"mean_net_r_stop"`
	MeanNetRTime            float64 `json:"mean_net_r_time"`
	ConditionalExpectedNetR float64 `json:"conditional_expected_net_r"`
	NetRP10                 float64 `json:"net_r_p10"`
	NetRP50                 float64 `json:"net_r_p50"`
	NetRP90                 float64 `json:"net_r_p90"`
	MeanHoldMS              int64   `json:"mean_hold_ms"`
	MeanMFER                float64 `json:"mean_mfe_r"`
	MeanMAER                float64 `json:"mean_mae_r"`
}

// CalibrateEmpirical computes regularized empirical base rates (Laplace alpha
// smoothing for probabilities) and conditional net R expectations plus
// separate p10/p50/p90 quantiles from strictly historical outcomes.
func CalibrateEmpirical(history []HistoricalOutcome, priorAlpha float64) (EmpiricalEstimate, error) {
	var est EmpiricalEstimate
	if len(history) == 0 {
		return est, errors.New("calibration requires non-empty history")
	}
	if priorAlpha < 0 || math.IsNaN(priorAlpha) || math.IsInf(priorAlpha, 0) {
		return est, errors.New("invalid prior alpha")
	}
	est.SampleSize = len(history)

	var targetN, stopN, timeN int
	var sumRTarget, sumRStop, sumRTime float64
	var sumHold int64
	var sumMFE, sumMAE float64
	var filledRs []float64

	for _, h := range history {
		if !h.Filled {
			continue
		}
		est.FilledCount++
		r := float64(h.NetRPPM) / 1_000_000.0
		filledRs = append(filledRs, r)
		sumHold += h.HoldMS
		sumMFE += float64(h.MFERPPM) / 1_000_000.0
		sumMAE += float64(h.MAERPPM) / 1_000_000.0
		switch h.OutcomeKind {
		case "target":
			targetN++
			sumRTarget += r
		case "stop":
			stopN++
			sumRStop += r
		default:
			timeN++
			sumRTime += r
		}
	}

	est.FillProb = (float64(est.FilledCount) + priorAlpha) / (float64(est.SampleSize) + 2*priorAlpha)
	if est.FilledCount == 0 {
		return est, nil
	}

	denom := float64(est.FilledCount) + 3*priorAlpha
	est.ProbTargetFirst = (float64(targetN) + priorAlpha) / denom
	est.ProbStopFirst = (float64(stopN) + priorAlpha) / denom
	est.ProbTimeExit = (float64(timeN) + priorAlpha) / denom

	if targetN > 0 {
		est.MeanNetRTarget = sumRTarget / float64(targetN)
	}
	if stopN > 0 {
		est.MeanNetRStop = sumRStop / float64(stopN)
	}
	if timeN > 0 {
		est.MeanNetRTime = sumRTime / float64(timeN)
	}

	// Expected conditional net R computed directly from outcome probabilities and conditional means
	// (never from averaging quantiles).
	est.ConditionalExpectedNetR = est.ProbTargetFirst*est.MeanNetRTarget +
		est.ProbStopFirst*est.MeanNetRStop +
		est.ProbTimeExit*est.MeanNetRTime

	slices.Sort(filledRs)
	est.NetRP10 = quantileSorted(filledRs, 0.10)
	est.NetRP50 = quantileSorted(filledRs, 0.50)
	est.NetRP90 = quantileSorted(filledRs, 0.90)
	est.MeanHoldMS = sumHold / int64(est.FilledCount)
	est.MeanMFER = sumMFE / float64(est.FilledCount)
	est.MeanMAER = sumMAE / float64(est.FilledCount)
	return est, nil
}

// ExpectedValueMicroUSDT computes per-candidate expected net value in micro-USDT:
// EV = P(fill) * E[net_pnl | fill] - model_and_data_cost.
func (e EmpiricalEstimate) ExpectedValueMicroUSDT(riskMicroUSDT, modelCostMicroUSDT int64) int64 {
	if riskMicroUSDT <= 0 {
		return -modelCostMicroUSDT
	}
	evTrade := e.FillProb * e.ConditionalExpectedNetR * float64(riskMicroUSDT)
	if math.IsNaN(evTrade) || math.IsInf(evTrade, 0) {
		return -modelCostMicroUSDT
	}
	rounded := math.Round(evTrade)
	if rounded >= float64(math.MaxInt64) {
		return math.MaxInt64 - max(modelCostMicroUSDT, 0)
	}
	if rounded <= float64(math.MinInt64) {
		return math.MinInt64
	}
	return int64(rounded) - modelCostMicroUSDT
}

// BrierScore measures probability calibration error (lower is better; 0 is perfect).
func BrierScore(probs []float64, outcomes []bool) (float64, error) {
	if len(probs) == 0 || len(probs) != len(outcomes) {
		return 0, errors.New("mismatched calibration slices")
	}
	var sum float64
	for i, p := range probs {
		if math.IsNaN(p) || p < 0 || p > 1 {
			return 0, errors.New("probability out of [0,1]")
		}
		y := 0.0
		if outcomes[i] {
			y = 1.0
		}
		d := p - y
		sum += d * d
	}
	return sum / float64(len(probs)), nil
}

// LogisticCalibrator is an L2-regularized binary logistic regression model
// trained strictly on past observations with z-score feature standardization
// learned from the training split only.
type LogisticCalibrator struct {
	Bias    float64
	Weights []float64
	Means   []float64
	Stds    []float64
}

// FitLogistic fits an L2-regularized logistic regression calibrator.
func FitLogistic(features [][]float64, labels []bool, l2 float64, epochs int, lr float64) (*LogisticCalibrator, error) {
	n := len(features)
	if n < 2 || len(labels) != n || len(features[0]) == 0 {
		return nil, errors.New("invalid logistic training set")
	}
	d := len(features[0])
	means := make([]float64, d)
	stds := make([]float64, d)
	for _, row := range features {
		if len(row) != d {
			return nil, errors.New("inconsistent feature dimension")
		}
		for j, v := range row {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, errors.New("non-finite training feature")
			}
			means[j] += v
		}
	}
	for j := range means {
		means[j] /= float64(n)
	}
	for _, row := range features {
		for j, v := range row {
			diff := v - means[j]
			stds[j] += diff * diff
		}
	}
	for j := range stds {
		stds[j] = math.Sqrt(stds[j] / float64(n))
		if stds[j] < 1e-12 {
			stds[j] = 1.0
		}
	}

	if epochs <= 0 {
		epochs = 200
	}
	if lr <= 0 {
		lr = 0.1
	}
	if l2 < 0 {
		l2 = 0
	}

	w := make([]float64, d)
	bias := 0.0
	for range epochs {
		gradB := 0.0
		gradW := make([]float64, d)
		for i, row := range features {
			z := bias
			for j, v := range row {
				z += w[j] * ((v - means[j]) / stds[j])
			}
			pred := sigmoid(z)
			y := 0.0
			if labels[i] {
				y = 1.0
			}
			err := pred - y
			gradB += err
			for j, v := range row {
				gradW[j] += err * ((v - means[j]) / stds[j])
			}
		}
		bias -= lr * (gradB / float64(n))
		for j := range w {
			w[j] -= lr * (gradW[j]/float64(n) + l2*w[j])
		}
	}
	return &LogisticCalibrator{Bias: bias, Weights: w, Means: means, Stds: stds}, nil
}

// Predict returns the calibrated probability in (0, 1).
func (m *LogisticCalibrator) Predict(features []float64) (float64, error) {
	if m == nil || len(features) != len(m.Weights) {
		return 0, errors.New("feature dimension mismatch")
	}
	z := m.Bias
	for j, v := range features {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, errors.New("non-finite prediction feature")
		}
		z += m.Weights[j] * ((v - m.Means[j]) / m.Stds[j])
	}
	return sigmoid(z), nil
}

func sigmoid(z float64) float64 {
	if z >= 0 {
		return 1.0 / (1.0 + math.Exp(-z))
	}
	ez := math.Exp(z)
	return ez / (1.0 + ez)
}

func quantileSorted(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}
