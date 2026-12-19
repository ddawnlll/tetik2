// This file aggregates raw per-seed records into report rows and evaluates the
// approved pass gates. It contains no I/O.
package lab

import (
	"fmt"
	"math"
	"sort"
)

func aggregateBaselinesNull(seeds []seedVariant001, variant string) []BaselineNullRow {
	var lessons int
	var alwaysByN, randomByN [4]int
	var randomEver int
	var randomFirst []int
	for _, s := range seeds {
		if s.Variant != variant {
			continue
		}
		lessons += s.Baseline.Lessons
		for i := range r0FixedNs {
			alwaysByN[i] += s.Baseline.AlwaysByN[i]
			randomByN[i] += s.Baseline.RandomByN[i]
		}
		randomEver += s.Baseline.RandomEver
		randomFirst = append(randomFirst, s.Baseline.RandomFirst...)
	}
	makeRows := func(counts [4]int) []RowRate {
		rows := make([]RowRate, 4)
		for i, n := range r0FixedNs {
			rows[i] = newRowRate(fmt.Sprintf("n=%d", n), counts[i], lessons)
		}
		return rows
	}
	neverRows := makeRows([4]int{})
	alwaysRows := makeRows(alwaysByN)
	randomRows := makeRows(randomByN)
	alwaysFC := FirstCrossing{}
	if lessons > 0 {
		alwaysFC = FirstCrossing{Count: lessons, Median: 1, P90: 1, Max: 1}
	} else {
		alwaysFC = FirstCrossing{Median: -1, P90: -1, Max: -1}
	}
	return []BaselineNullRow{
		{Name: "never-enter", Rows: neverRows, Ever: newRowRate("ever[400]", 0, lessons), FirstCrossing: FirstCrossing{Median: -1, P90: -1, Max: -1}},
		{Name: "always-enter", Rows: alwaysRows, Ever: newRowRate("ever[400]", lessons, lessons), FirstCrossing: alwaysFC},
		{Name: "random", Rows: randomRows, Ever: newRowRate("ever[400]", randomEver, lessons), FirstCrossing: firstCrossing(randomFirst)},
	}
}

func aggregateBaselinesWorld(seeds []seed002Result, label string) []BaselineWorldRow {
	var worlds, alwaysDet, alwaysSel, randomDet, randomSel int
	var alwaysNetR, randomNetR float64
	var randomFirst, randomClusters []int
	for _, s := range seeds {
		b := s.Baselines[label]
		if b == nil {
			continue
		}
		worlds += b.Worlds
		alwaysDet += b.AlwaysDetected
		alwaysSel += b.AlwaysSelected
		alwaysNetR += b.AlwaysNetRSum
		randomDet += b.RandomDetected
		randomSel += b.RandomSelected
		randomNetR += b.RandomNetRSum
		randomFirst = append(randomFirst, b.RandomFirst...)
		randomClusters = append(randomClusters, b.RandomClusters...)
	}
	meanAlways, meanRandom := 0.0, 0.0
	if alwaysSel > 0 {
		meanAlways = alwaysNetR / float64(alwaysSel)
	}
	if randomSel > 0 {
		meanRandom = randomNetR / float64(randomSel)
	}
	alwaysTrades, alwaysClusters := -1.0, -1.0
	if alwaysDet > 0 {
		alwaysTrades, alwaysClusters = 1, 1
	}
	return []BaselineWorldRow{
		{
			Name:                      "never-enter",
			Detection:                 newRowRate("detection", 0, worlds),
			MedianTradesToSelection:   -1,
			MedianClustersToSelection: -1,
			MeanNetRSelected:          0,
			SelectedEpisodes:          0,
		},
		{
			Name:                      "always-enter",
			Detection:                 newRowRate("detection", alwaysDet, worlds),
			MedianTradesToSelection:   alwaysTrades,
			MedianClustersToSelection: alwaysClusters,
			MeanNetRSelected:          meanAlways,
			SelectedEpisodes:          alwaysSel,
		},
		{
			Name:                      "random",
			Detection:                 newRowRate("detection", randomDet, worlds),
			MedianTradesToSelection:   medianInts(randomFirst),
			MedianClustersToSelection: medianInts(randomClusters),
			MeanNetRSelected:          meanRandom,
			SelectedEpisodes:          randomSel,
		},
	}
}

// buildVariant001Result computes the current-rule (R0) 001 report for one variant.
func buildVariant001Result(seeds []seedVariant001, variant string) VariantResult001 {
	var recs []*candRecord
	var firstIdx []int
	var ranFirst []int
	for i := range seeds {
		for j := range seeds[i].Candidates {
			if seeds[i].Candidates[j].Variant == variant {
				recs = append(recs, &seeds[i].Candidates[j])
			}
		}
	}
	total := len(recs)
	fixedCounts := [4]int{}
	ever := 0
	for _, r := range recs {
		for k := range r0FixedNs {
			if r.Eval.R0Fixed[k] {
				fixedCounts[k]++
			}
		}
		if r.Eval.R0Ever {
			ever++
			firstIdx = append(firstIdx, r.Eval.R0First)
		}
	}
	rows := make([]RowRate, 4)
	var failed []string
	for k, n := range r0FixedNs {
		rows[k] = newRowRate(fmt.Sprintf("n=%d", n), fixedCounts[k], total)
		if !rows[k].CalibrationPass {
			failed = append(failed, fmt.Sprintf("%s n=%d Wilson [%.4f,%.4f]", variant, n, rows[k].WilsonLower, rows[k].WilsonUpper))
		}
	}
	everRow := newRowRate("ever[400]", ever, total)
	if !everRow.CalibrationPass {
		failed = append(failed, fmt.Sprintf("%s ever[400] Wilson [%.4f,%.4f]", variant, everRow.WilsonLower, everRow.WilsonUpper))
	}
	_ = ranFirst
	return VariantResult001{
		Variant:       variant,
		R0Rows:        rows,
		R0Ever:        everRow,
		FirstCrossing: firstCrossing(firstIdx),
		Baselines:     aggregateBaselinesNull(seeds, variant),
		Gate:          GateVerdict{Pass: len(failed) == 0, Failed: failed},
	}
}

func blockedVariant001() VariantResult001 {
	return VariantResult001{
		Variant:       "001c",
		Blocked:       true,
		BlockedReason: "no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it",
		Gate:          GateVerdict{Pass: false, Failed: []string{"001c BLOCKED -- not evaluated"}},
	}
}

func worldRowsFromSeeds(seeds []seed002Result, label string, rule string) []RuleKResult {
	var recs []*candRecord
	attempts, rejected := 0, 0
	for i := range seeds {
		attempts += seeds[i].Attempts
		rejected += seeds[i].Rejected
		for j := range seeds[i].Candidates {
			if seeds[i].Candidates[j].Variant == "002-k"+label {
				recs = append(recs, &seeds[i].Candidates[j])
			}
		}
	}
	det, medTrades, medClusters, cdet, cmed := worldRuleStats(rule, recs)
	return []RuleKResult{{
		K:                       kValue(label),
		KLabel:                  label,
		Detection:               det,
		MedianTrades:            medTrades,
		MedianClusters:          medClusters,
		ClusteredDetection:      cdet,
		ClusteredMedianClusters: cmed,
	}}
}

func kValue(label string) float64 {
	for _, kv := range world002Ks {
		if kv.Label == label {
			return kv.K
		}
	}
	return 0
}

// worldRuleStats computes counts, medians and clustered companion for a rule
// over a set of world candidates.
func worldRuleStats(rule string, recs []*candRecord) (det RowRate, medTrades, medClusters float64, cdet RowRate, cmed float64) {
	total := len(recs)
	combined, diffOnly, inPos := 0, 0, 0
	var trades, clusters []float64
	cCount := 0
	var cClusters []float64
	inPosApplicable := rule != "R0"
	for _, rec := range recs {
		switch rule {
		case "R0":
			if rec.Eval.R0Ever {
				combined++
				trades = append(trades, float64(rec.Eval.R0First))
				clusters = append(clusters, float64(rec.ClustersR0))
			}
			diffOnly = combined
		case "R1":
			if rec.Eval.R1Promote {
				combined++
				trades = append(trades, float64(rec.Eval.R1DecisionN))
				clusters = append(clusters, float64(rec.ClustersR1))
			}
			if rec.Eval.R1DiffPass {
				diffOnly++
			}
			if rec.Eval.R1InPass {
				inPos++
			}
		case "R2":
			if rec.Eval.R2PromoteN > 0 {
				combined++
				trades = append(trades, float64(rec.Eval.R2PromoteN))
				clusters = append(clusters, float64(rec.ClustersR2))
			}
			if rec.Eval.R2DiffN > 0 {
				diffOnly++
			}
			if rec.Eval.R2InPosN > 0 {
				inPos++
			}
		case "R3":
			if rec.R3Promote {
				combined++
				trades = append(trades, float64(rec.Eval.R1DecisionN))
				clusters = append(clusters, float64(rec.ClustersR1))
			}
			if rec.BHReject {
				diffOnly++
			}
			if rec.Eval.R1InPass {
				inPos++
			}
		case "R4":
			if rec.R4Promote {
				combined++
				trades = append(trades, float64(rec.Eval.R1DecisionN))
				clusters = append(clusters, float64(rec.ClustersR1))
			}
			if rec.BHReject {
				diffOnly++
			}
			if rec.Eval.R1InPass {
				inPos++
			}
		}
		if rec.Clustered != nil {
			var promoted bool
			var idx int
			switch rule {
			case "R0":
				promoted = rec.Clustered.R0Ever
				idx = rec.Clustered.R0First
			case "R1":
				promoted = rec.Clustered.R1Promote
				idx = rec.Clustered.R1DecisionN
			case "R2":
				promoted = rec.Clustered.R2PromoteN > 0
				idx = rec.Clustered.R2PromoteN
			case "R3":
				promoted = rec.ClusteredR3
				idx = rec.Clustered.R1DecisionN
			case "R4":
				promoted = rec.ClusteredR4
				idx = rec.Clustered.R1DecisionN
			}
			if promoted {
				cCount++
				cClusters = append(cClusters, float64(idx))
			}
		}
	}
	det = newReportRow("detection", combined, total, diffOnly, inPos, inPosApplicable)
	medTrades = median(trades)
	medClusters = median(clusters)
	cdet = newRowRate("clustered detection", cCount, total)
	cmed = median(cClusters)
	return
}

func neverEnterZeroWorld(baselines []BaselineWorldRow) (bool, string) {
	for _, b := range baselines {
		if b.Name == "never-enter" && (b.Detection.Count != 0 || b.Detection.Rate != 0) {
			return false, fmt.Sprintf("never-enter detection count=%d", b.Detection.Count)
		}
	}
	return true, "never-enter detection count 0"
}

// evaluateWorldGates applies the 002 gates. The median-trades <=100 gate and
// the median monotonicity gate apply only to R2; other rules report medians
// without gating on them.
func evaluateWorldGates(rule string, rows []RuleKResult) ([]GateCheck, GateVerdict) {
	var checks []GateCheck
	if len(rows) != 4 {
		checks = append(checks, GateCheck{Name: "four k rows present", Pass: false, Detail: fmt.Sprintf("got %d rows", len(rows))})
		return checks, GateVerdict{Pass: false, Failed: []string{"four k rows present"}}
	}
	byK := map[float64]RuleKResult{}
	for _, r := range rows {
		byK[math.Round(r.K*100)/100] = r
	}
	row0 := byK[0]
	row025 := byK[0.25]
	row050 := byK[0.5]
	row100 := byK[1.0]

	control := row0.Detection.WilsonLower <= 0.05 && row0.Detection.WilsonUpper <= 0.065
	checks = append(checks, GateCheck{
		Name:   "k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065",
		Pass:   control,
		Detail: fmt.Sprintf("rate %.4f Wilson [%.4f, %.4f]", row0.Detection.Rate, row0.Detection.WilsonLower, row0.Detection.WilsonUpper),
	})
	checks = append(checks, GateCheck{
		Name:   "k=0.25 detection >= 0.20",
		Pass:   row025.Detection.Rate >= 0.20,
		Detail: fmt.Sprintf("rate %.4f", row025.Detection.Rate),
	})
	checks = append(checks, GateCheck{
		Name:   "k=0.50 detection >= 0.50",
		Pass:   row050.Detection.Rate >= 0.50,
		Detail: fmt.Sprintf("rate %.4f", row050.Detection.Rate),
	})
	checks = append(checks, GateCheck{
		Name:   "k=1.00 detection >= 0.80",
		Pass:   row100.Detection.Rate >= 0.80,
		Detail: fmt.Sprintf("rate %.4f", row100.Detection.Rate),
	})
	if rule == "R2" {
		pass := row100.MedianTrades >= 0 && row100.MedianTrades <= 100
		checks = append(checks, GateCheck{
			Name:   "R2 only: k=1.00 median trades <= 100",
			Pass:   pass,
			Detail: fmt.Sprintf("median trades %.2f", row100.MedianTrades),
		})
	}
	mono := row0.Detection.Rate <= row025.Detection.Rate &&
		row025.Detection.Rate <= row050.Detection.Rate &&
		row050.Detection.Rate <= row100.Detection.Rate
	checks = append(checks, GateCheck{
		Name:   "detection non-decreasing in k",
		Pass:   mono,
		Detail: fmt.Sprintf("%.4f <= %.4f <= %.4f <= %.4f", row0.Detection.Rate, row025.Detection.Rate, row050.Detection.Rate, row100.Detection.Rate),
	})
	if rule == "R2" {
		// Median trades must be non-increasing in k where defined.
		ok := true
		var defined []float64
		for _, r := range []RuleKResult{row0, row025, row050, row100} {
			if r.MedianTrades >= 0 {
				defined = append(defined, r.MedianTrades)
			}
		}
		for i := 1; i < len(defined); i++ {
			if defined[i] > defined[i-1] {
				ok = false
			}
		}
		checks = append(checks, GateCheck{
			Name:   "R2 only: median trades non-increasing across k where defined",
			Pass:   ok,
			Detail: fmt.Sprintf("medians %v", defined),
		})
	}
	var failed []string
	for _, c := range checks {
		if !c.Pass {
			failed = append(failed, c.Name+" ("+c.Detail+")")
		}
	}
	return checks, GateVerdict{Pass: len(failed) == 0, Failed: failed}
}

func buildResults001(run001 []seedVariant001) Results001 {
	res := Results001{
		Rule: "R0",
		Variants: []VariantResult001{
			buildVariant001Result(run001, "001a"),
			buildVariant001Result(run001, "001b"),
			blockedVariant001(),
		},
	}
	if res.Variants[0].Gate.Pass && res.Variants[1].Gate.Pass {
		res.Verdict = "PASS"
	} else {
		res.Verdict = "FAIL (expected finding for R0 under the approved plans; harness validity is decided by experiment 000)"
	}
	return res
}

func buildResults002(run002 []seed002Result) Results002 {
	res := Results002{Rule: "R0", TradesGate: "applies only to R2; medians for other rules are reported without gating"}
	var rows []RuleKResult
	for _, kv := range world002Ks {
		r := worldRowsFromSeeds(run002, kv.Label, "R0")[0]
		rows = append(rows, r)
		var attempts, rejected, worlds int
		for _, s := range run002 {
			attempts += s.Attempts
			rejected += s.Rejected
			for j := range s.Candidates {
				if s.Candidates[j].Variant == "002-k"+kv.Label {
					worlds++
				}
			}
		}
		worldsBaselines := aggregateBaselinesWorld(run002, kv.Label)
		_, detail := neverEnterZeroWorld(worldsBaselines)
		_ = detail
		res.Rows = append(res.Rows, WorldKResult{
			K:                       kv.K,
			KLabel:                  kv.Label,
			Worlds:                  worlds,
			Attempts:                attempts,
			Rejected:                rejected,
			Detection:               r.Detection,
			MedianTrades:            r.MedianTrades,
			MedianClusters:          r.MedianClusters,
			ClusteredDetection:      r.ClusteredDetection,
			ClusteredMedianClusters: r.ClusteredMedianClusters,
			Baselines:               worldsBaselines,
		})
	}
	neverOK := true
	var neverDetail string
	for _, row := range res.Rows {
		ok, d := neverEnterZeroWorld(row.Baselines)
		if !ok {
			neverOK = false
			neverDetail = d
		}
	}
	if neverDetail == "" {
		neverDetail = "never-enter detection count 0 at every k"
	}
	checks, verdict := evaluateWorldGates("R0", rows)
	checks = append(checks, GateCheck{Name: "baseline sanity: never-enter detection 0 for every k", Pass: neverOK, Detail: neverDetail})
	if !neverOK {
		verdict.Pass = false
		verdict.Failed = append(verdict.Failed, "never-enter baseline sanity")
	}
	res.GateChecks = checks
	res.Gate = verdict
	return res
}

func sortSeedVariant001(res []seedVariant001) {
	sort.Slice(res, func(i, j int) bool {
		if res[i].Seed != res[j].Seed {
			return res[i].Seed < res[j].Seed
		}
		return res[i].Letter < res[j].Letter
	})
}
