// This file generates the synthetic worlds for the lab experiments.
//
// 001a/001b are per-lesson null streams; 002 is a two-regime GARCH(1,1)
// Student-t candle world with an exogenous setup marker X and a planted edge.
// All draws come from deterministic PCG streams keyed as the approved plans
// specify; no global RNG, network or exchange access is used.
package lab

import (
	"fmt"
	"math"
	"math/rand/v2"
)

const (
	labBaseTimestampMS = int64(1736121600000) // 2025-01-06T00:00:00Z
	barStepMS          = int64(300000)        // 5 minutes
	dayMS              = int64(86400000)
)

const (
	world002Bars     = 4000
	world002BurnIn   = 500
	world002Usable   = world002Bars - world002BurnIn // 3500
	world002H        = 6
	world002RUnit    = 0.005
	world002Cost     = 0.10
	world002Cap      = 400
	world002Possible = world002Usable / (world002H + 1) // 500 episode-grid slots
)

// drawStdT4 returns a standardized Student-t variate with df=4 and unit variance.
func drawStdT4(r *rand.Rand) float64 {
	chi2 := 2 * (r.ExpFloat64() + r.ExpFloat64()) // chi-square with 4 df
	t := r.NormFloat64() / math.Sqrt(chi2/4)
	return t / math.Sqrt2
}

// 001 ---------------------------------------------------------------------

type lesson001 struct {
	LessonID     string
	LessonIndex  int
	Direction    int
	EnterType    bool
	Observations []Observation
}

func lesson001Key(variantLetter string, seed uint64, lessonIndex int) string {
	return fmt.Sprintf("001|%s|%d|%d|rng", variantLetter, seed, lessonIndex)
}

// generateLesson001 builds the 400 evidence items of one null lesson.
//
// Support is an independent coin (p=0.5 for 001a, p=0.60 for 001b). Condition
// membership is deterministic 1-in-5 (items 5,10,...,400) so the fixed effect
// rules see exactly N_in=50 and N_out=200 at n=250. NetR is a standardized
// Student-t(4) in R units minus the 0.10 R round-trip cost, drawn independently
// of support and condition so the true in-minus-out effect is zero.
func generateLesson001(variantLetter string, seed uint64, lessonIndex int) lesson001 {
	pSupport := 0.5
	direction := 1
	enterType := true
	if variantLetter == "b" {
		pSupport = 0.60
		direction = -1
		enterType = false
	}
	rng := NewStream(lesson001Key(variantLetter, seed, lessonIndex))
	lessonID := fmt.Sprintf("001%s-%d-%04d", variantLetter, seed, lessonIndex)
	obs := make([]Observation, 0, 400)
	for j := 0; j < 400; j++ {
		support := rng.Float64() < pSupport
		netR := drawStdT4(rng) - world002Cost
		ts := labBaseTimestampMS + int64(j)*barStepMS
		obs = append(obs, Observation{
			LessonID:    lessonID,
			TimestampMS: ts,
			InCondition: (j+1)%5 == 0,
			Support:     support,
			NetR:        netR,
		})
	}
	return lesson001{
		LessonID:     lessonID,
		LessonIndex:  lessonIndex,
		Direction:    direction,
		EnterType:    enterType,
		Observations: obs,
	}
}

// 002 ---------------------------------------------------------------------

type world002Base struct {
	Seed              uint64
	WorldIdx          int
	Attempt           int
	UsableReturns     []float64 // indices 0..3499 correspond to bars 500..3999
	InCondition       []bool    // 500 episode-grid slots
	EpisodeTimestamps []int64
	EpisodeClusters   []int64
}

func world002Key(seed uint64, attempt int) string {
	return fmt.Sprintf("002|world|%d|%d", seed, attempt)
}

// generateWorld002Base draws one independent 4,000-bar candle world and
// validates that both regimes have at least 100 usable bars. The planted edge
// is not part of the base path; it is added per k when episodes are computed.
func generateWorld002Base(seed uint64, attempt int, worldIdx int) (world002Base, bool) {
	rng := NewStream(world002Key(seed, attempt))
	sigmas := [2]float64{0.0015, 0.0035}
	drifts := [2]float64{0.00002, -0.00003}
	const (
		alpha = 0.08
		beta  = 0.90
	)
	regime := 0
	if rng.Float64() < 0.5 {
		regime = 1
	}
	returns := make([]float64, world002Bars)
	counts := [2]int{}
	var h, epsPrev float64
	for i := 0; i < world002Bars; i++ {
		if i > 0 && rng.Float64() < 0.002 {
			regime = 1 - regime
		}
		if i == 0 {
			h = sigmas[regime] * sigmas[regime]
		} else {
			omega := sigmas[regime] * sigmas[regime] * (1 - alpha - beta)
			h = omega + alpha*epsPrev*epsPrev + beta*h
		}
		z := drawStdT4(rng)
		eps := math.Sqrt(h) * z
		returns[i] = drifts[regime] + eps
		epsPrev = eps
		if i >= world002BurnIn {
			counts[regime]++
		}
	}
	if counts[0] < 100 || counts[1] < 100 {
		return world002Base{}, false
	}
	usable := make([]float64, world002Usable)
	copy(usable, returns[world002BurnIn:])
	inCondition := make([]bool, world002Possible)
	timestamps := make([]int64, world002Possible)
	clusters := make([]int64, world002Possible)
	for e := 0; e < world002Possible; e++ {
		inCondition[e] = rng.Float64() < 0.20
		bar := world002BurnIn + e*(world002H+1)
		ts := labBaseTimestampMS + int64(bar)*barStepMS
		timestamps[e] = ts
		clusters[e] = ts / dayMS
	}
	return world002Base{
		Seed:              seed,
		WorldIdx:          worldIdx,
		Attempt:           attempt,
		UsableReturns:     usable,
		InCondition:       inCondition,
		EpisodeTimestamps: timestamps,
		EpisodeClusters:   clusters,
	}, true
}

// buildEpisodes002 returns the capped (<=400) episode stream for one k value
// and the prefix count of distinct UTC-day clusters.
func buildEpisodes002(base world002Base, k float64, kLabel string) ([]Observation, []int) {
	n := world002Possible
	if n > world002Cap {
		n = world002Cap
	}
	obs := make([]Observation, n)
	prefix := make([]int, n+1)
	lessonID := "002-setup-" + kLabel
	var lastCluster int64 = -1
	distinct := 0
	for e := 0; e < n; e++ {
		sum := 0.0
		start := e * (world002H + 1)
		for j := start + 1; j <= start+world002H; j++ {
			sum += base.UsableReturns[j]
		}
		netR := sum/world002RUnit - world002Cost
		if base.InCondition[e] {
			netR += k
		}
		cl := base.EpisodeClusters[e]
		if cl != lastCluster {
			distinct++
			lastCluster = cl
		}
		prefix[e+1] = distinct
		obs[e] = Observation{
			LessonID:    lessonID,
			TimestampMS: base.EpisodeTimestamps[e],
			InCondition: base.InCondition[e],
			Support:     netR > 0,
			NetR:        netR,
		}
	}
	return obs, prefix
}

// collapseByDay002 collapses one episode stream into one evidence item per UTC
// day: NetR is the day mean over the stream's episodes, Support is mean>0, and
// InCondition is true when the day contains at least one in-condition episode.
func collapseByDay002(obs []Observation) ([]Observation, []int) {
	var items []Observation
	for i := 0; i < len(obs); {
		day := obs[i].TimestampMS / dayMS
		sum := 0.0
		anyIn := false
		j := i
		for j < len(obs) && obs[j].TimestampMS/dayMS == day {
			sum += obs[j].NetR
			anyIn = anyIn || obs[j].InCondition
			j++
		}
		meanR := sum / float64(j-i)
		items = append(items, Observation{
			LessonID:    obs[i].LessonID,
			TimestampMS: obs[i].TimestampMS,
			InCondition: anyIn,
			Support:     meanR > 0,
			NetR:        meanR,
		})
		i = j
	}
	prefix := make([]int, len(items)+1)
	for i := range items {
		prefix[i+1] = i + 1
	}
	return items, prefix
}

// baselineRandom002 reports whether the trivial random baseline selects the
// given episode, using the approved tuple-keyed deterministic PCG stream.
func baselineRandom002(seed uint64, worldIdx, kIdx, episodeIdx int) bool {
	key := fmt.Sprintf("002|%d|baseline:random|w%d|k%d|e%d", seed, worldIdx, kIdx, episodeIdx)
	return NewStream(key).Float64() < 0.5
}

// brokenCoin002 draws one B2 coin for a 002 observation.
func brokenCoin002(seed uint64, variant string, worldIdx, episodeIdx int) bool {
	key := fmt.Sprintf("002|%d|%s|B2|w%d|e%d", seed, variant, worldIdx, episodeIdx)
	return NewStream(key).Float64() < 0.5
}

// baselineRandom001 reports whether the trivial random baseline selects 001
// evidence item (lessonIndex, itemIndex).
func baselineRandom001(variantLetter string, seed uint64, lessonIndex, itemIndex int) bool {
	key := fmt.Sprintf("001|%d|%s|baseline:random|l%d|i%d", seed, variantLetter, lessonIndex, itemIndex)
	return NewStream(key).Float64() < 0.5
}

// brokenCoin001 draws one B2 coin for a 001 observation.
func brokenCoin001(seed uint64, variantLetter string, lessonIndex, itemIndex int) bool {
	key := fmt.Sprintf("001|%d|%s|B2|l%d|i%d", seed, variantLetter, lessonIndex, itemIndex)
	return NewStream(key).Float64() < 0.5
}
