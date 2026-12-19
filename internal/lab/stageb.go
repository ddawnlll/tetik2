// This file orchestrates Stage B: it runs the experiments, applies the R3/R4
// Benjamini-Hochberg families (current-run, per experiment and rule family),
// builds experiments 000/001/002/003 results, appends the audit log and writes
// artifacts through the report renderer.
package lab

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	seeds001 = []uint64{1100, 1101, 1102, 1103, 1104, 1105, 1106, 1107, 1108, 1109}
	seeds002 = []uint64{2100, 2101, 2102, 2103, 2104, 2105, 2106, 2107, 2108, 2109}
	seeds003 = []uint64{3100, 3101, 3102, 3103, 3104, 3105, 3106, 3107, 3108, 3109}
	seeds000 = []uint64{1000, 1001, 1002, 1003, 1004}
	rulesAll = []string{"R0", "R1", "R2", "R3", "R4"}
)

const lessonsPerSeed = 2000

type rawDataset struct {
	run001    []seedVariant001
	run002    []seed002Result
	run003001 []seedVariant001
	run003002 []seed002Result
}

type StageBConfig struct {
	OutDir           string
	TrialsPath       string
	Commit           string
	Command          string
	Workers          int
	DeterminismCheck bool
}

func computeAll(workers int) (*rawDataset, error) {
	ds := &rawDataset{}
	ds.run001 = compute001(seeds001, lessonsPerSeed, true, workers)
	sortSeedVariant001(ds.run001)
	ds.run002 = compute002(seeds002, true, workers)
	for _, r := range ds.run002 {
		if r.Err != nil {
			return nil, r.Err
		}
	}
	ds.run003001 = compute001(seeds003, lessonsPerSeed, false, workers)
	sortSeedVariant001(ds.run003001)
	ds.run003002 = compute002(seeds003, false, workers)
	for _, r := range ds.run003002 {
		if r.Err != nil {
			return nil, r.Err
		}
	}
	return ds, nil
}

// BH ----------------------------------------------------------------------

func bhApply(recs []*candRecord, name string, pFn func(*candRecord) float64, set func(*candRecord, bool)) BHFamilyInfo {
	m := len(recs)
	info := BHFamilyInfo{Name: name, M: m}
	if m == 0 {
		return info
	}
	order := make([]int, m)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		pi, pj := pFn(recs[order[i]]), pFn(recs[order[j]])
		if pi != pj {
			return pi < pj
		}
		return recs[order[i]].CandidateID < recs[order[j]].CandidateID
	})
	const q = 0.05
	rStar := 0
	for r := 1; r <= m; r++ {
		p := pFn(recs[order[r-1]])
		if p <= float64(r)/float64(m)*q {
			rStar = r
		}
	}
	info.RStar = rStar
	if rStar > 0 {
		info.CriticalP = pFn(recs[order[rStar-1]])
		info.ThresholdAtRStar = float64(rStar) / float64(m) * q
	}
	promoted := 0
	for _, rec := range recs {
		rej := rStar > 0 && pFn(rec) <= info.CriticalP
		if rej {
			promoted++
		}
		set(rec, rej)
	}
	info.PromotedCandidates = promoted
	return info
}

func applyBH003(run001 []seedVariant001, run002 []seed002Result) []BHFamilyInfo {
	var fam001, fam002, fam002c []*candRecord
	for i := range run001 {
		for j := range run001[i].Candidates {
			fam001 = append(fam001, &run001[i].Candidates[j])
		}
	}
	for i := range run002 {
		for j := range run002[i].Candidates {
			rec := &run002[i].Candidates[j]
			fam002 = append(fam002, rec)
			fam002c = append(fam002c, rec)
		}
	}
	infos := []BHFamilyInfo{
		bhApply(fam001, "001 (001a+001b)", func(r *candRecord) float64 { return r.Eval.R1PDiff }, func(r *candRecord, b bool) { r.BHReject = b }),
		bhApply(fam002, "002 (all k)", func(r *candRecord) float64 { return r.Eval.R1PDiff }, func(r *candRecord, b bool) { r.BHReject = b }),
		bhApply(fam002c, "002 (all k, clustered companion)", func(r *candRecord) float64 {
			if r.Clustered == nil {
				return 1
			}
			return r.Clustered.R1PDiff
		}, func(r *candRecord, b bool) { r.ClusteredBH = b }),
	}
	// R3 requires the BH rejection plus the in>0 gate for enter-type lessons;
	// R4 additionally requires both chronological windows.
	for _, rec := range fam001 {
		enter := rec.Variant != "001b"
		rec.R3Promote = rec.BHReject && (!enter || rec.Eval.R1InPass)
		rec.R4Promote = rec.R3Promote && rec.Eval.R4WindowsPass
	}
	for _, rec := range fam002 {
		rec.R3Promote = rec.BHReject && rec.Eval.R1InPass
		rec.R4Promote = rec.R3Promote && rec.Eval.R4WindowsPass
		rec.ClusteredR3 = rec.ClusteredBH && rec.Clustered != nil && rec.Clustered.R1InPass
		rec.ClusteredR4 = rec.ClusteredR3 && rec.Clustered != nil && rec.Clustered.R4WindowsPass
	}
	return infos
}

// 003 result builders ------------------------------------------------------

func recordsForVariant(seeds []seedVariant001, variant string) []*candRecord {
	var out []*candRecord
	for i := range seeds {
		if seeds[i].Variant != variant {
			continue
		}
		for j := range seeds[i].Candidates {
			out = append(out, &seeds[i].Candidates[j])
		}
	}
	return out
}

func calibrationFailed(label string, row RowRate) string {
	if row.CalibrationPass {
		return ""
	}
	return fmt.Sprintf("%s Wilson [%.4f,%.4f]", label, row.WilsonLower, row.WilsonUpper)
}

func nullVariantForRule(rule, variant string, recs []*candRecord) RuleNullVariant {
	total := len(recs)
	enter := variant != "001b"
	out := RuleNullVariant{Variant: variant}
	var failed []string
	var promotedIdx []int

	if rule == "R0" {
		fixed := [4]int{}
		ever := 0
		for _, rec := range recs {
			for k := range r0FixedNs {
				if rec.Eval.R0Fixed[k] {
					fixed[k]++
				}
			}
			if rec.Eval.R0Ever {
				ever++
				promotedIdx = append(promotedIdx, rec.Eval.R0First)
			}
		}
		for k, n := range r0FixedNs {
			row := newRowRate(fmt.Sprintf("n=%d", n), fixed[k], total)
			out.Rows = append(out.Rows, row)
			if msg := calibrationFailed(fmt.Sprintf("%s n=%d", variant, n), row); msg != "" {
				failed = append(failed, msg)
			}
		}
		everRow := newRowRate("ever[400]", ever, total)
		out.Ever = everRow
		if msg := calibrationFailed(fmt.Sprintf("%s ever[400]", variant), everRow); msg != "" {
			failed = append(failed, msg)
		}
	} else if rule == "R1" || rule == "R3" || rule == "R4" {
		combined, diffOnly, inPos := 0, 0, 0
		for _, rec := range recs {
			switch rule {
			case "R1":
				if rec.Eval.R1Promote {
					combined++
					promotedIdx = append(promotedIdx, rec.Eval.R1DecisionN)
				}
				if rec.Eval.R1DiffPass {
					diffOnly++
				}
			case "R3":
				if rec.R3Promote {
					combined++
					promotedIdx = append(promotedIdx, rec.Eval.R1DecisionN)
				}
				if rec.BHReject {
					diffOnly++
				}
			case "R4":
				if rec.R4Promote {
					combined++
					promotedIdx = append(promotedIdx, rec.Eval.R1DecisionN)
				}
				if rec.BHReject {
					diffOnly++
				}
			}
			if rec.Eval.R1InPass {
				inPos++
			}
		}
		label := "decision n=250"
		if rule == "R3" {
			label = "decision n=250 (BH)"
		} else if rule == "R4" {
			label = "decision n=250 (BH + 2 windows)"
		}
		row := newReportRow(label, combined, total, diffOnly, inPos, enter)
		out.Rows = append(out.Rows, row)
		out.Ever = newRowRate("ever[400]", combined, total)
		if msg := calibrationFailed(fmt.Sprintf("%s %s", variant, label), row); msg != "" {
			failed = append(failed, msg)
		}
	} else if rule == "R2" {
		for _, n := range r2LookNs {
			combined, diffOnly, inPos := 0, 0, 0
			for _, rec := range recs {
				if r2PromotedBy(rec.Eval, n) {
					combined++
					if rec.Eval.R2PromoteN == n {
						promotedIdx = append(promotedIdx, rec.Eval.R2PromoteN)
					}
				}
				if r2DiffBy(rec.Eval, n) {
					diffOnly++
				}
				if rec.Eval.R2InPosN > 0 && rec.Eval.R2InPosN <= n {
					inPos++
				}
			}
			row := newReportRow(fmt.Sprintf("look n=%d", n), combined, total, diffOnly, inPos, enter)
			out.Rows = append(out.Rows, row)
			if n == 400 {
				out.Ever = newRowRate("ever[400]", combined, total)
				if msg := calibrationFailed(fmt.Sprintf("%s look n=400", variant), row); msg != "" {
					failed = append(failed, msg)
				}
			}
		}
	}
	out.FirstCrossing = firstCrossing(promotedIdx)
	out.Gate = GateVerdict{Pass: len(failed) == 0, Failed: failed}
	return out
}

func blockedNullVariant() RuleNullVariant {
	return RuleNullVariant{
		Variant:       "001c",
		Blocked:       true,
		BlockedReason: "no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it",
		Gate:          GateVerdict{Pass: false, Failed: []string{"001c BLOCKED -- not evaluated"}},
	}
}

func buildRuleNullResult(rule string, run001 []seedVariant001) RuleNullResult {
	res := RuleNullResult{Rule: rule}
	var failed []string
	for _, variant := range []string{"001a", "001b"} {
		recs := recordsForVariant(run001, variant)
		vr := nullVariantForRule(rule, variant, recs)
		res.Variants = append(res.Variants, vr)
		for _, f := range vr.Gate.Failed {
			failed = append(failed, f)
		}
	}
	res.Variants = append(res.Variants, blockedNullVariant())
	res.Gate = GateVerdict{Pass: len(failed) == 0, Failed: failed}
	return res
}

func recordsForWorldLabel(seeds []seed002Result, label string) []*candRecord {
	var out []*candRecord
	for i := range seeds {
		for j := range seeds[i].Candidates {
			if seeds[i].Candidates[j].Variant == "002-k"+label {
				out = append(out, &seeds[i].Candidates[j])
			}
		}
	}
	return out
}

func buildRuleWorldResult(rule string, run002 []seed002Result) RuleWorldResult {
	res := RuleWorldResult{Rule: rule}
	for _, kv := range world002Ks {
		recs := recordsForWorldLabel(run002, kv.Label)
		det, medT, medC, cdet, cmed := worldRuleStats(rule, recs)
		row := RuleKResult{
			K:                       kv.K,
			KLabel:                  kv.Label,
			Detection:               det,
			MedianTrades:            medT,
			MedianClusters:          medC,
			ClusteredDetection:      cdet,
			ClusteredMedianClusters: cmed,
		}
		if det.Rate >= 0.80 && cdet.Rate < 0.80 {
			row.ReversalFlag = true
		}
		res.Rows = append(res.Rows, row)
	}
	checks, verdict := evaluateWorldGates(rule, res.Rows)
	neverOK := true
	var detailParts []string
	for _, kv := range world002Ks {
		bl := aggregateBaselinesWorld(run002, kv.Label)
		ok, d := neverEnterZeroWorld(bl)
		if !ok {
			neverOK = false
		}
		detailParts = append(detailParts, fmt.Sprintf("k=%s:%s", kv.Label, d))
	}
	checks = append(checks, GateCheck{
		Name:   "baseline sanity: never-enter detection 0 for every k",
		Pass:   neverOK,
		Detail: strings.Join(detailParts, "; "),
	})
	if !neverOK {
		verdict.Pass = false
		verdict.Failed = append(verdict.Failed, "baseline sanity: never-enter detection 0 for every k")
	}
	res.GateChecks = checks
	res.Gate = verdict
	return res
}

func buildResults003(run001 []seedVariant001, run002 []seed002Result, bh []BHFamilyInfo) Results003 {
	thresholds := r2Thresholds()
	looks := r2LookNs
	res := Results003{
		Rules:           rulesAll,
		TradesGateScope: "median trades <= 100 at k=1.00 applies only to R2; medians for all other rules are reported without gating",
		ClusteredNote:   "A 3,500-bar world spans ~12.2 UTC days. Collapsing each UTC day into one evidence item leaves at most ~13 day-items per world, so R1-R4 fixed-n minima (250 episodes, R4 window minima) cannot be reached on the clustered stream; their clustered detection is reported as 0 with that cause. R0 and baselines can decide on the day stream.",
		R2Thresholds:    thresholds[:],
		R2LookNs:        looks[:],
	}
	res.BHFamilies = bh
	for _, rule := range rulesAll {
		res.NullCalibration = append(res.NullCalibration, buildRuleNullResult(rule, run001))
		res.PlantedPattern = append(res.PlantedPattern, buildRuleWorldResult(rule, run002))
	}
	for _, variant := range []string{"001a", "001b"} {
		bl := aggregateBaselinesNull(run001, variant)
		for i := range bl {
			bl[i].Name = variant + ":" + bl[i].Name
		}
		res.BaselinesNull = append(res.BaselinesNull, bl...)
	}
	for _, kv := range world002Ks {
		res.BaselinesWorld = append(res.BaselinesWorld, KBaselineTable{K: kv.K, Rows: aggregateBaselinesWorld(run002, kv.Label)})
	}

	// Trade-off table and per-rule verdicts.
	for ri, rule := range rulesAll {
		nr := res.NullCalibration[ri]
		wr := res.PlantedPattern[ri]
		var fpA, fpB float64 = -1, -1
		for _, v := range nr.Variants {
			if v.Blocked {
				continue
			}
			if v.Variant == "001a" {
				fpA = v.Ever.Rate
			} else if v.Variant == "001b" {
				fpB = v.Ever.Rate
			}
		}
		rowByK := map[float64]RuleKResult{}
		for _, r := range wr.Rows {
			rowByK[mathRound2(r.K)] = r
		}
		trade := TradeoffRow{
			Rule:            rule,
			FalsePromotionA: fpA,
			FalsePromotionB: fpB,
			Detection025:    rowByK[0.25].Detection.Rate,
			Detection050:    rowByK[0.5].Detection.Rate,
			Detection100:    rowByK[1.0].Detection.Rate,
			MedianTrades100: rowByK[1.0].MedianTrades,
			ClusteredDet100: rowByK[1.0].ClusteredDetection.Rate,
		}
		res.Tradeoff = append(res.Tradeoff, trade)

		verdict := RuleVerdict{
			Rule:          rule,
			NullGatePass:  nr.Gate.Pass,
			WorldGatePass: wr.Gate.Pass,
			OverallPass:   nr.Gate.Pass && wr.Gate.Pass,
		}
		for _, f := range nr.Gate.Failed {
			verdict.Failed = append(verdict.Failed, "null gate: "+f)
		}
		for _, f := range wr.Gate.Failed {
			verdict.Failed = append(verdict.Failed, "002 gate: "+f)
		}
		if verdict.OverallPass {
			verdict.Decision = fmt.Sprintf("%s: PASS (null calibration and 002 gates hold)", rule)
		} else {
			verdict.Decision = fmt.Sprintf("%s: FAIL (%s)", rule, strings.Join(verdict.Failed, "; "))
		}
		res.Verdicts = append(res.Verdicts, verdict)
	}
	return res
}

func mathRound2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}

// 000 result builder -------------------------------------------------------

func brokenNullVariant(learner string, run001 []seedVariant001, variant string) BrokenNullRow {
	var total int
	var fixed [4]int
	var ever int
	var firsts []int
	for _, s := range run001 {
		if s.Variant != variant {
			continue
		}
		total += s.Broken.Total
		if learner == "B1" {
			for k := range r0FixedNs {
				fixed[k] += s.Broken.B1ByN[k]
			}
			ever += s.Broken.B1Ever
			firsts = append(firsts, s.Broken.B1First...)
		} else {
			for k := range r0FixedNs {
				fixed[k] += s.Broken.B2ByN[k]
			}
			ever += s.Broken.B2Ever
			firsts = append(firsts, s.Broken.B2First...)
		}
	}
	out := BrokenNullRow{Variant: variant}
	var failed []string
	for k, n := range r0FixedNs {
		row := newRowRate(fmt.Sprintf("n=%d", n), fixed[k], total)
		out.Rows = append(out.Rows, row)
		if msg := calibrationFailed(fmt.Sprintf("%s n=%d", variant, n), row); msg != "" {
			failed = append(failed, msg)
		}
	}
	out.Ever = newRowRate("ever[400]", ever, total)
	if msg := calibrationFailed(fmt.Sprintf("%s ever[400]", variant), out.Ever); msg != "" {
		failed = append(failed, msg)
	}
	out.FirstCrossing = firstCrossing(firsts)
	out.Gate = GateVerdict{Pass: len(failed) == 0, Failed: failed}
	return out
}

func buildBrokenLearner(learner string, run001 []seedVariant001, run002 []seed002Result) BrokenLearnerResult {
	out := BrokenLearnerResult{Learner: learner}
	var failed []string
	out.Null001 = []BrokenNullRow{
		brokenNullVariant(learner, run001, "001a"),
		brokenNullVariant(learner, run001, "001b"),
	}
	for _, v := range out.Null001 {
		for _, f := range v.Gate.Failed {
			failed = append(failed, "001 "+f)
		}
	}
	out.Pass001 = out.Null001[0].Gate.Pass && out.Null001[1].Gate.Pass

	var rows []RuleKResult
	for _, kv := range world002Ks {
		var total, ever int
		var firsts, clusters []int
		for _, s := range run002 {
			if s.Broken == nil || s.Broken[kv.Label] == nil {
				continue
			}
			b := s.Broken[kv.Label]
			total += b.Total
			if learner == "B1" {
				ever += b.B1Ever
				firsts = append(firsts, b.B1First...)
				clusters = append(clusters, b.B1Clusters...)
			} else {
				ever += b.B2Ever
				firsts = append(firsts, b.B2First...)
				clusters = append(clusters, b.B2Clusters...)
			}
		}
		rows = append(rows, RuleKResult{
			K:                       kv.K,
			KLabel:                  kv.Label,
			Detection:               newRowRate("detection", ever, total),
			MedianTrades:            medianInts(firsts),
			MedianClusters:          medianInts(clusters),
			ClusteredDetection:      newRowRate("clustered (n/a)", ever, total),
			ClusteredMedianClusters: -1,
		})
	}
	checks, verdict := evaluateWorldGates(learner, rows)
	baselineOK := true
	for _, kv := range world002Ks {
		ok, _ := neverEnterZeroWorld(aggregateBaselinesWorld(run002, kv.Label))
		if !ok {
			baselineOK = false
		}
	}
	checks = append(checks, GateCheck{Name: "baseline sanity: never-enter detection 0 for every k", Pass: baselineOK, Detail: "checked from 002 baselines"})
	if !baselineOK {
		verdict.Pass = false
		verdict.Failed = append(verdict.Failed, "baseline sanity")
	}
	for _, r := range rows {
		row := BrokenWorldRow{
			K:              r.K,
			Detection:      r.Detection,
			MedianTrades:   r.MedianTrades,
			MedianClusters: r.MedianClusters,
		}
		rowPass := true
		for _, c := range checks {
			match := strings.Contains(c.Name, "k="+r.KLabel)
			if r.KLabel == "0.00" && strings.Contains(c.Name, "k=0 control") {
				match = true
			}
			if match {
				row.Gates = append(row.Gates, c)
				if !c.Pass {
					rowPass = false
				}
			}
		}
		row.Pass = rowPass
		out.Worlds002 = append(out.Worlds002, row)
	}
	out.Pass002 = verdict.Pass
	out.Valid = out.Pass001 && out.Pass002
	for _, f := range verdict.Failed {
		failed = append(failed, "002 "+f)
	}
	out.Failed = failed
	return out
}

func baselineNamesPresent(rows []BaselineNullRow, prefix string) (bool, []string) {
	names := map[string]bool{}
	for _, r := range rows {
		names[strings.TrimPrefix(r.Name, prefix+":")] = true
	}
	var missing []string
	for _, want := range []string{"never-enter", "always-enter", "random"} {
		if !names[want] {
			missing = append(missing, want)
		}
	}
	return len(missing) == 0, missing
}

func worldBaselineNamesPresent(rows []BaselineWorldRow) (bool, []string) {
	names := map[string]bool{}
	for _, r := range rows {
		names[r.Name] = true
	}
	var missing []string
	for _, want := range []string{"never-enter", "always-enter", "random"} {
		if !names[want] {
			missing = append(missing, want)
		}
	}
	return len(missing) == 0, missing
}

func buildResults000(run001 []seedVariant001, run002 []seed002Result, res001 Results001, res002 Results002, res003 Results003, det DeterminismCheck) Results000 {
	res := Results000{Determinism: det}
	for _, learner := range []string{"B1", "B2"} {
		br := buildBrokenLearner(learner, run001, run002)
		res.BrokenLearners = append(res.BrokenLearners, br)
		if br.Valid {
			res.BrokenValidCount++
		}
		if br.Pass001 {
			res.BrokenPassAnyExperiment++
		}
		if br.Pass002 {
			res.BrokenPassAnyExperiment++
		}
	}

	addNullCheck := func(exp, rule, variant string, rows []BaselineNullRow, prefix string) {
		present, missing := baselineNamesPresent(rows, prefix)
		zero := false
		detail := "missing: " + strings.Join(missing, ",")
		if present {
			for _, r := range rows {
				if strings.TrimPrefix(r.Name, prefix+":") == "never-enter" {
					zero = r.Ever.Count == 0
					detail = fmt.Sprintf("never-enter promotion count=%d", r.Ever.Count)
				}
			}
		}
		res.BaselineChecks = append(res.BaselineChecks, BaselinePresence{
			Experiment: exp, Rule: rule, Variant: variant,
			Present: present, NeverEnterZero: zero, Detail: detail,
		})
	}
	addWorldCheck := func(exp, rule, variant string, rows []BaselineWorldRow) {
		present, missing := worldBaselineNamesPresent(rows)
		zero := false
		detail := "missing: " + strings.Join(missing, ",")
		if present {
			for _, r := range rows {
				if r.Name == "never-enter" {
					zero = r.Detection.Count == 0
					detail = fmt.Sprintf("never-enter detection count=%d", r.Detection.Count)
				}
			}
		}
		res.BaselineChecks = append(res.BaselineChecks, BaselinePresence{
			Experiment: exp, Rule: rule, Variant: variant,
			Present: present, NeverEnterZero: zero, Detail: detail,
		})
	}

	for _, v := range res001.Variants {
		if v.Blocked {
			continue
		}
		addNullCheck("001", "R0", v.Variant, v.Baselines, "")
	}
	for _, row := range res002.Rows {
		addWorldCheck("002", "R0", "k="+row.KLabel, row.Baselines)
	}
	for _, prefix := range []string{"001a", "001b"} {
		var rows []BaselineNullRow
		for _, v := range res003.BaselinesNull {
			if strings.HasPrefix(v.Name, prefix+":") {
				rows = append(rows, v)
			}
		}
		addNullCheck("003", "all", prefix, rows, prefix)
	}
	for _, kt := range res003.BaselinesWorld {
		addWorldCheck("003", "all", fmt.Sprintf("k=%.2f", kt.K), kt.Rows)
	}

	allOK := true
	for _, c := range res.BaselineChecks {
		if !c.Present || !c.NeverEnterZero {
			allOK = false
		}
	}
	res.BaselineChecksPass = allOK

	var failed []string
	if res.BrokenValidCount != 0 {
		failed = append(failed, fmt.Sprintf("broken_valid_count=%d", res.BrokenValidCount))
	}
	if res.BrokenPassAnyExperiment != 0 {
		failed = append(failed, fmt.Sprintf("broken_pass_any_experiment=%d", res.BrokenPassAnyExperiment))
	}
	if !res.BaselineChecksPass {
		failed = append(failed, "baseline presence/sanity check failed")
	}
	if det.Performed && !det.Identical {
		failed = append(failed, "determinism re-run produced different result bytes")
	}
	res.Gate = GateVerdict{Pass: len(failed) == 0, Failed: failed}
	if res.Gate.Pass {
		res.Verdict = "PASS"
	} else {
		res.Verdict = "FAIL: " + strings.Join(failed, "; ")
	}
	return res
}

// Deterministic results digest -------------------------------------------

func resultsDigest(r0 Results000, r1 Results001, r2 Results002, r3 Results003) string {
	// Exclude wall-clock / environment metadata and the determinism block from
	// the deterministic digest.
	r0.Determinism = DeterminismCheck{}
	payload := struct {
		R000 Results000 `json:"results_000"`
		R001 Results001 `json:"results_001"`
		R002 Results002 `json:"results_002"`
		R003 Results003 `json:"results_003"`
	}{r0, r1, r2, r3}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Trials logging ----------------------------------------------------------

func appendTrials(cfg StageBConfig, ds *rawDataset, res000 Results000, res003 Results003) (string, error) {
	runner := Runner{TrialsPath: cfg.TrialsPath, GitCommit: cfg.Commit, Now: time.Now}
	ctx := context.Background()

	// 001: one line per seed per variant.
	for _, s := range ds.run001 {
		payload := map[string]any{
			"variant":              s.Variant,
			"lessons":              s.Lessons,
			"baseline_random_ever": s.Baseline.RandomEver,
			"baseline_never_ever":  s.Baseline.NeverEver,
			"broken_B1_ever":       s.Broken.B1Ever,
			"broken_B2_ever":       s.Broken.B2Ever,
		}
		r0Fixed := [4]int{}
		r0Ever := 0
		for j := range s.Candidates {
			for k := range r0FixedNs {
				if s.Candidates[j].Eval.R0Fixed[k] {
					r0Fixed[k]++
				}
			}
			if s.Candidates[j].Eval.R0Ever {
				r0Ever++
			}
		}
		payload["r0_fixed_counts"] = map[string]int{
			"10":  r0Fixed[0],
			"30":  r0Fixed[1],
			"50":  r0Fixed[2],
			"100": r0Fixed[3],
		}
		payload["r0_ever"] = r0Ever
		params := map[string]any{"variant": s.Variant, "lessons_per_seed": lessonsPerSeed, "items_per_lesson": 400, "trials_jsonl_role": "append-only audit log"}
		seed, variant := s.Seed, s.Variant
		if _, err := runner.Run(ctx, "001", seed, params, func(context.Context) (any, error) { return payload, nil }); err != nil {
			return "", fmt.Errorf("001 trial %d %s: %w", seed, variant, err)
		}
	}

	// 002: one line per master seed (all k in the result).
	for _, s := range ds.run002 {
		resByK := map[string]any{}
		for _, kv := range world002Ks {
			det := 0
			worlds := 0
			for j := range s.Candidates {
				if s.Candidates[j].Variant == "002-k"+kv.Label {
					worlds++
					if s.Candidates[j].Eval.R0Ever {
						det++
					}
				}
			}
			resByK[kv.Label] = map[string]any{"worlds": worlds, "r0_detection_count": det}
		}
		payload := map[string]any{"attempts": s.Attempts, "rejected_worlds": s.Rejected, "by_k": resByK}
		params := map[string]any{"worlds_valid_per_seed": map[string]int{"0.00": 300, "0.25": 100, "0.50": 100, "1.00": 100}, "bars": world002Bars, "burn_in": world002BurnIn, "episode_cap": world002Cap, "trials_jsonl_role": "append-only audit log"}
		seed := s.Seed
		if _, err := runner.Run(ctx, "002", seed, params, func(context.Context) (any, error) { return payload, nil }); err != nil {
			return "", fmt.Errorf("002 trial %d: %w", seed, err)
		}
	}

	// 003: one line per seed per part (001a, 001b, 002-all-k).
	for _, seed := range seeds003 {
		for _, variant := range []string{"001a", "001b"} {
			counts := map[string]int{}
			for _, s := range ds.run003001 {
				if s.Seed != seed || s.Variant != variant {
					continue
				}
				for j := range s.Candidates {
					rec := &s.Candidates[j]
					if rec.Eval.R0Ever {
						counts["R0"]++
					}
					if rec.Eval.R1Promote {
						counts["R1"]++
					}
					if rec.Eval.R2PromoteN > 0 {
						counts["R2"]++
					}
					if rec.R3Promote {
						counts["R3"]++
					}
					if rec.R4Promote {
						counts["R4"]++
					}
				}
			}
			payload := map[string]any{"part": variant, "lessons": lessonsPerSeed, "promotion_counts": counts}
			params := map[string]any{"part": variant, "lessons_per_seed": lessonsPerSeed, "items": 400, "bh_family": "001 (001a+001b)", "trials_jsonl_role": "append-only audit log"}
			if _, err := runner.Run(ctx, "003", seed, params, func(context.Context) (any, error) { return payload, nil }); err != nil {
				return "", fmt.Errorf("003 trial %d %s: %w", seed, variant, err)
			}
		}
		countsByK := map[string]any{}
		for _, kv := range world002Ks {
			counts := map[string]int{}
			for _, s := range ds.run003002 {
				if s.Seed != seed {
					continue
				}
				for j := range s.Candidates {
					rec := &s.Candidates[j]
					if rec.Variant != "002-k"+kv.Label {
						continue
					}
					if rec.Eval.R0Ever {
						counts["R0"]++
					}
					if rec.Eval.R1Promote {
						counts["R1"]++
					}
					if rec.Eval.R2PromoteN > 0 {
						counts["R2"]++
					}
					if rec.R3Promote {
						counts["R3"]++
					}
					if rec.R4Promote {
						counts["R4"]++
					}
				}
			}
			countsByK[kv.Label] = counts
		}
		payload := map[string]any{"part": "002", "detection_counts_by_k": countsByK}
		params := map[string]any{"part": "002", "k_values": []float64{0, 0.25, 0.5, 1}, "bh_family": "002 (all k)", "trials_jsonl_role": "append-only audit log"}
		if _, err := runner.Run(ctx, "003", seed, params, func(context.Context) (any, error) { return payload, nil }); err != nil {
			return "", fmt.Errorf("003 trial %d 002: %w", seed, err)
		}
	}

	// 000: one line per self-test seed, wrapping the exact 001/002 samples.
	for _, seed := range seeds000 {
		payload := map[string]any{
			"broken_valid_count":         res000.BrokenValidCount,
			"broken_pass_any_experiment": res000.BrokenPassAnyExperiment,
			"baseline_checks_pass":       res000.BaselineChecksPass,
			"verdict":                    res000.Verdict,
		}
		params := map[string]any{"wrapper": "exact 001 (001a,001b) and 002 samples; 001c BLOCKED", "self_test_master_seeds": seeds000, "trials_jsonl_role": "append-only audit log"}
		if _, err := runner.Run(ctx, "000", seed, params, func(context.Context) (any, error) { return payload, nil }); err != nil {
			return "", fmt.Errorf("000 trial %d: %w", seed, err)
		}
	}

	data, err := os.ReadFile(cfg.TrialsPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Stage B entry point ------------------------------------------------------

func RunStageB(cfg StageBConfig) (*StageBResults, error) {
	if cfg.Workers < 1 {
		cfg.Workers = 2
	}
	ds, err := computeAll(cfg.Workers)
	if err != nil {
		return nil, err
	}
	res001base := buildResults001(ds.run001)
	res002base := buildResults002(ds.run002)
	bh := applyBH003(ds.run003001, ds.run003002)
	res003base := buildResults003(ds.run003001, ds.run003002, bh)
	res000base := buildResults000(ds.run001, ds.run002, res001base, res002base, res003base, DeterminismCheck{})
	digest1 := resultsDigest(res000base, res001base, res002base, res003base)

	det := DeterminismCheck{Performed: false}
	if cfg.DeterminismCheck {
		ds2, err := computeAll(cfg.Workers)
		if err != nil {
			return nil, err
		}
		r1 := buildResults001(ds2.run001)
		r2 := buildResults002(ds2.run002)
		bh2 := applyBH003(ds2.run003001, ds2.run003002)
		r3 := buildResults003(ds2.run003001, ds2.run003002, bh2)
		r0 := buildResults000(ds2.run001, ds2.run002, r1, r2, r3, DeterminismCheck{})
		digest2 := resultsDigest(r0, r1, r2, r3)
		det = DeterminismCheck{Performed: true, Identical: digest1 == digest2, Digest1: digest1, Digest2: digest2}
	}
	res000base.Determinism = det
	digest := resultsDigest(res000base, res001base, res002base, res003base)

	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cfg.OutDir, "results"), 0o755); err != nil {
		return nil, err
	}
	trialsSHA, err := appendTrials(cfg, ds, res000base, res003base)
	if err != nil {
		return nil, err
	}
	meta := Meta{
		Commit:              cfg.Commit,
		Command:             cfg.Command,
		TrialsSHA256:        trialsSHA,
		DeterministicDigest: digest,
		Seeds001:            seeds001,
		Seeds002:            seeds002,
		Seeds003:            seeds003,
		Seeds000:            seeds000,
	}
	out := &StageBResults{Meta: meta, R000: res000base, R001: res001base, R002: res002base, R003: res003base}
	if err := WriteArtifacts(cfg.OutDir, out); err != nil {
		return nil, err
	}
	return out, nil
}
