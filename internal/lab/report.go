// This file renders the deterministic results JSON files and the four
// markdown lab reports from a StageBResults value.
package lab

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

func fmtRate(r RowRate) string {
	return fmt.Sprintf("%.4f [%.4f, %.4f] (%d/%d)", r.Rate, r.WilsonLower, r.WilsonUpper, r.Count, r.Total)
}

func fmtRateNoWilson(r RowRate) string {
	return fmt.Sprintf("%.4f (%d/%d)", r.Rate, r.Count, r.Total)
}

func fmtNum(v float64) string {
	if v < 0 {
		return "n/a"
	}
	if v == math.Trunc(v) {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

func fmtP(v float64) string {
	if math.IsNaN(v) || v < 0 {
		return "n/a"
	}
	if v == 0 {
		return "0"
	}
	if v < 1e-4 {
		return fmt.Sprintf("%.3e", v)
	}
	return fmt.Sprintf("%.4f", v)
}

func gateWord(pass bool) string {
	if pass {
		return "PASS"
	}
	return "FAIL"
}

func seedsLine(seeds []uint64) string {
	parts := make([]string, len(seeds))
	for i, s := range seeds {
		parts[i] = fmt.Sprintf("%d", s)
	}
	return strings.Join(parts, ", ")
}

func metaLines(m Meta) string {
	return fmt.Sprintf("- Command: `%s`\n- Git commit of the harness used for this run: `%s`\n- `docs/lab/trials.jsonl` SHA-256 (audit log, after this run): `%s`\n- Deterministic result digest (SHA-256 over results 000–003, metadata and timestamps excluded): `%s`\n",
		m.Command, m.Commit, m.TrialsSHA256, m.DeterministicDigest)
}

func renderBaselineNullTable(builders []BaselineNullRow) string {
	var b strings.Builder
	b.WriteString("| baseline | n=10 | n=30 | n=50 | n=100 | ever[400] | first selection median / p90 / max |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, row := range builders {
		vals := make([]string, 4)
		for i := range vals {
			vals[i] = fmtRateNoWilson(row.Rows[i])
		}
		b.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s | %s | %s / %s / %s |\n",
			row.Name, vals[0], vals[1], vals[2], vals[3], fmtRateNoWilson(row.Ever),
			fmtNum(row.FirstCrossing.Median), fmtNum(row.FirstCrossing.P90), fmtNum(row.FirstCrossing.Max)))
	}
	return b.String()
}

func renderBaselineWorldTable(rows []BaselineWorldRow) string {
	var b strings.Builder
	b.WriteString("| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %.4f | %d |\n",
			r.Name, fmtRate(r.Detection), fmtNum(r.MedianTradesToSelection), fmtNum(r.MedianClustersToSelection), r.MeanNetRSelected, r.SelectedEpisodes))
	}
	return b.String()
}

func renderNullRuleTables(rule string, nr RuleNullResult) string {
	var b strings.Builder
	for _, v := range nr.Variants {
		b.WriteString(fmt.Sprintf("\n#### %s — %s\n\n", rule, v.Variant))
		if v.Blocked {
			b.WriteString("BLOCKED: " + v.BlockedReason + ". Not evaluated and excluded from the gate.\n")
			continue
		}
		b.WriteString("| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, r := range v.Rows {
			inPosCol := "n/a"
			if r.InPosApplicable {
				inPosCol = fmt.Sprintf("%.4f (%d/%d)", r.InPosRate, r.InPosCount, r.Total)
			} else if r.InPosCount > 0 {
				inPosCol = fmt.Sprintf("%.4f (%d/%d) (reported, not gated for skip orientation)", r.InPosRate, r.InPosCount, r.Total)
			}
			diffCol := "n/a (binary rule)"
			if rule != "R0" {
				diffCol = fmt.Sprintf("%.4f (%d/%d)", r.DiffOnlyRate, r.DiffOnlyCount, r.Total)
			}
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s |\n",
				r.Label, diffCol, inPosCol, fmtRate(r), gateWord(r.CalibrationPass)))
		}
		everDiff, everIn := "n/a (binary rule)", "n/a"
		if rule != "R0" {
			everDiff, everIn = "—", "—"
		}
		b.WriteString(fmt.Sprintf("| ever[400] | %s | %s | %s | %s |\n",
			everDiff, everIn, fmtRate(v.Ever), gateWord(v.Ever.CalibrationPass)))
		b.WriteString(fmt.Sprintf("\nFirst promotion index (when promoted): count=%d median=%s p90=%s max=%s\n",
			v.FirstCrossing.Count, fmtNum(v.FirstCrossing.Median), fmtNum(v.FirstCrossing.P90), fmtNum(v.FirstCrossing.Max)))
		b.WriteString(fmt.Sprintf("\nGate: %s", gateWord(v.Gate.Pass)))
		if !v.Gate.Pass {
			b.WriteString(" — failed: " + strings.Join(v.Gate.Failed, "; "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func renderWorldRuleTable(rw RuleWorldResult) string {
	var b strings.Builder
	b.WriteString("| k | detection combined (rate, Wilson 95%) | diff-only rate | in>0-only rate | median trades | median clusters | clustered detection (rate, Wilson 95%) | clustered median day-clusters | reversal flag |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, r := range rw.Rows {
		diffCol := "n/a"
		inCol := "n/a"
		if r.Detection.InPosApplicable || r.Detection.DiffOnlyCount > 0 {
			diffCol = fmt.Sprintf("%.4f (%d/%d)", r.Detection.DiffOnlyRate, r.Detection.DiffOnlyCount, r.Detection.Total)
			inCol = fmt.Sprintf("%.4f (%d/%d)", r.Detection.InPosRate, r.Detection.InPosCount, r.Detection.Total)
		}
		b.WriteString(fmt.Sprintf("| %.2f | %s | %s | %s | %s | %s | %s | %s | %t |\n",
			r.K, fmtRate(r.Detection), diffCol, inCol, fmtNum(r.MedianTrades), fmtNum(r.MedianClusters),
			fmtRate(r.ClusteredDetection), fmtNum(r.ClusteredMedianClusters), r.ReversalFlag))
	}
	b.WriteString("\nGate checks:\n\n| check | pass | detail |\n| --- | --- | --- |\n")
	for _, c := range rw.GateChecks {
		b.WriteString(fmt.Sprintf("| %s | %s | %s |\n", c.Name, gateWord(c.Pass), c.Detail))
	}
	return b.String()
}

// WriteArtifacts writes JSON results, digest and the four markdown reports.
func WriteArtifacts(outDir string, res *StageBResults) error {
	if err := os.MkdirAll(filepath.Join(outDir, "results"), 0o755); err != nil {
		return err
	}
	type jsonPack struct {
		Meta    Meta `json:"meta"`
		Results any  `json:"results"`
	}
	packs := []struct {
		name    string
		results any
	}{
		{"000", res.R000}, {"001", res.R001}, {"002", res.R002}, {"003", res.R003},
	}
	for _, p := range packs {
		data, err := json.MarshalIndent(jsonPack{Meta: res.Meta, Results: p.results}, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
		if err := os.WriteFile(filepath.Join(outDir, "results", p.name+".json"), data, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(outDir, "results", "digest.txt"), []byte(res.Meta.DeterministicDigest+"\n"), 0o644); err != nil {
		return err
	}

	writeReport := func(name, body string) error {
		return os.WriteFile(filepath.Join(outDir, name), []byte(body), 0o644)
	}

	// 001 report.
	var b strings.Builder
	b.WriteString("# Experiment 001 report — Null world (current rule R0)\n\n")
	b.WriteString("Status: Stage B run complete. Approved plans applied (Wilson calibration gates, 001b base-rate answer, 001c blocked).\n\n")
	b.WriteString(metaLines(res.Meta))
	b.WriteString(fmt.Sprintf("- Master seeds: %s\n- Sample: 2,000 independent lessons per master seed × 10 seeds × 400 items = 20,000 lessons per synthetic variant.\n", seedsLine(res.Meta.Seeds001)))
	b.WriteString("- Condition membership in 001a/001b is a deterministic 1-in-5 pattern (items 5, 10, …, 400), so R1–R4 see exactly N_in=50 and N_out=200 at n=250. NetR is standardized Student-t(df=4) minus the 0.10 R round-trip cost, drawn independently of support and condition (true in-minus-out effect zero).\n")
	b.WriteString("- 001b is the approved biased base-rate trap: support (skipping avoided a loss) with probability 0.60, skip orientation (direction −1).\n\n")
	b.WriteString("## Verdict\n\n")
	b.WriteString(fmt.Sprintf("- R0 on 001a: **%s**\n- R0 on 001b: **%s**\n- 001c: **BLOCKED** (owner decision 2026-12-19: no episode dataset provided; excluded from the gate; other experiments are not blocked on it)\n- Overall 001 verdict for R0: %s\n\n",
		gateWord(res.R001.Variants[0].Gate.Pass), gateWord(res.R001.Variants[1].Gate.Pass), res.R001.Verdict))
	for _, v := range res.R001.Variants {
		if v.Blocked {
			b.WriteString("## 001c — BLOCKED\n\n" + v.BlockedReason + "\n\nNo numbers were produced and no synthetic substitute was used.\n\n")
			continue
		}
		b.WriteString(fmt.Sprintf("## %s\n\n", v.Variant))
		b.WriteString("| evidence n | false promotion (rate, Wilson 95%) | calibration gate (lower ≤ 0.05 AND upper ≤ 0.065) |\n")
		b.WriteString("| --- | --- | --- |\n")
		for _, r := range v.R0Rows {
			b.WriteString(fmt.Sprintf("| %s | %s | %s |\n", r.Label, fmtRate(r), gateWord(r.CalibrationPass)))
		}
		b.WriteString(fmt.Sprintf("| ever[400] | %s | %s |\n\n", fmtRate(v.R0Ever), gateWord(v.R0Ever.CalibrationPass)))
		b.WriteString(fmt.Sprintf("First-crossing evidence index (promoted lessons): count=%d median=%s p90=%s max=%s\n\n",
			v.FirstCrossing.Count, fmtNum(v.FirstCrossing.Median), fmtNum(v.FirstCrossing.P90), fmtNum(v.FirstCrossing.Max)))
		b.WriteString(fmt.Sprintf("Gate: **%s**", gateWord(v.Gate.Pass)))
		if !v.Gate.Pass {
			b.WriteString(" — failed: " + strings.Join(v.Gate.Failed, "; "))
		}
		b.WriteString("\n\n### Trivial baselines (" + v.Variant + ")\n\n")
		b.WriteString(renderBaselineNullTable(v.Baselines))
		b.WriteString("\n")
	}
	b.WriteString("## Notes\n\n")
	b.WriteString("- R0 is expected to fail 001 under the approved plans. That is a finding, not a harness failure; experiment 000 decides harness validity.\n")
	b.WriteString("- The calibration gate is the approved Wilson condition: lower bound ≤ 0.05 AND upper bound ≤ 0.065 (replaces the point-estimate ≤ 0.05 wording).\n")
	b.WriteString("- Baselines are reported beside every table and are never accepted as learners.\n")
	if err := writeReport("001-report.md", b.String()); err != nil {
		return err
	}

	// 002 report.
	b.Reset()
	b.WriteString("# Experiment 002 report — Planted pattern (current rule R0)\n\n")
	b.WriteString("Status: Stage B run complete. Approved world parameters and gates applied.\n\n")
	b.WriteString(metaLines(res.Meta))
	b.WriteString(fmt.Sprintf("- Master seeds: %s\n- Sample: 300 worlds per seed at k=0 (3,000 total); 100 worlds per seed at k=0.25, 0.50 and 1.00 (1,000 each). Base price paths are shared across k per world index; k>0 uses the first 100 valid worlds of each seed. Total 6,000 world-k candidates.\n", seedsLine(res.Meta.Seeds002)))
	b.WriteString("- World: 4,000 five-minute bars (500 burn-in, 3,500 usable), two Markov regimes (σ 0.0015/0.0035, drift +0.00002/−0.00003, switch 0.002), GARCH(1,1) α=0.08 β=0.90, standardized Student-t(4). Episode grid every H+1=7 usable bars: X fires with p=0.20 (in-condition) and the next H=6 bars are ineligible, so in/out windows never overlap; NetR = forward 6-bar log return / R_unit + inCondition·k − c, R_unit=0.005, c=0.10. Evidence cap 400 episodes per world (500 possible).\n")
	b.WriteString("- k=0 uses 3,000 worlds (300×10 seeds) per the approved change.\n\n")
	b.WriteString("## Verdict\n\n")
	b.WriteString(fmt.Sprintf("- R0 002 gates: **%s**\n", gateWord(res.R002.Gate.Pass)))
	if !res.R002.Gate.Pass {
		b.WriteString("- Failed gates: " + strings.Join(res.R002.Gate.Failed, "; ") + "\n")
	}
	b.WriteString("\n## Detection and net-R metrics by k\n\n")
	b.WriteString("| k | worlds | attempts | rejected worlds | R0 detection (rate, Wilson 95%) | median trades to detection | median clusters to detection | clustered detection (rate, Wilson 95%) | clustered median day-clusters |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, r := range res.R002.Rows {
		b.WriteString(fmt.Sprintf("| %.2f | %d | %d | %d | %s | %s | %s | %s | %s |\n",
			r.K, r.Worlds, r.Attempts, r.Rejected, fmtRate(r.Detection), fmtNum(r.MedianTrades), fmtNum(r.MedianClusters), fmtRate(r.ClusteredDetection), fmtNum(r.ClusteredMedianClusters)))
	}
	b.WriteString("\n## Gate checks\n\n| check | pass | detail |\n| --- | --- | --- |\n")
	for _, c := range res.R002.GateChecks {
		b.WriteString(fmt.Sprintf("| %s | %s | %s |\n", c.Name, gateWord(c.Pass), c.Detail))
	}
	b.WriteString("\n## Trivial baselines by k\n")
	for _, r := range res.R002.Rows {
		b.WriteString(fmt.Sprintf("\n### k=%.2f\n\n", r.K))
		b.WriteString(renderBaselineWorldTable(r.Baselines))
	}
	b.WriteString("\n## Notes\n\n")
	b.WriteString("- The k=0 control gate uses the approved Wilson condition: lower ≤ 0.05 AND upper ≤ 0.065.\n")
	b.WriteString("- The median-trades ≤ 100 gate at k=1.00 applies only to R2. R0's median is reported here without gating; R1–R4 medians are reported without gating in experiment 003.\n")
	b.WriteString("- Clustered companion: each UTC day of the capped episode stream is collapsed into one evidence item (Support = day mean NetR > 0; NetR = day mean NetR). A 3,500-bar world spans ~12.2 UTC days, so the fixed-sample candidate rules in 003 cannot reach their 250-episode minimum on the clustered stream; that limitation is reported there.\n")
	b.WriteString("- World rejections (fewer than 100 usable bars in either regime) are counted and regenerated with the next deterministic world index. Attempts and rejected-world columns refer to the shared base-path generation per seed (300 valid worlds per seed) and are the same for every k row.\n")
	if err := writeReport("002-report.md", b.String()); err != nil {
		return err
	}

	// 003 report.
	b.Reset()
	b.WriteString("# Experiment 003 report — Candidate rules R0–R4\n\n")
	b.WriteString("Status: Stage B run complete. Approved changes applied (Wilson calibration gates, enter-type in>0 test, R2-only median gate, current-run BH family scope).\n\n")
	b.WriteString(metaLines(res.Meta))
	b.WriteString(fmt.Sprintf("- Master seeds: %s\n- Sample: identical to 001/002 — 2,000 lessons per seed × 10 seeds × 400 items for 001a and 001b (20,000 lessons each); 300 worlds per seed at k=0 (3,000) and 100 per seed at k=0.25, 0.50, 1.00 (1,000 each).\n", seedsLine(res.Meta.Seeds003)))
	b.WriteString("- 001c stays **BLOCKED** (no episode dataset) and is excluded from gates; no other experiment is blocked on it.\n")
	b.WriteString("- R3/R4 Benjamini-Hochberg family (approved change 4): M = distinct candidates within the same experiment and rule family in the current run. Synthetic candidates from other experiments never enter the family. `trials.jsonl` is an append-only audit log only and is not an input to R3/R4. The Stage B families are shown below.\n")
	b.WriteString("- Fees (approved change 2): R1–R4 use net returns after the 0.10 R round-trip cost, so the in-minus-out difference cancels the cost; for enter-type lessons R1–R4 also require the in-condition mean net R > 0 (one-sided one-sample t-test, same alpha). Both tests are reported.\n\n")
	b.WriteString("## Benjamini-Hochberg families\n\n| family | M (distinct candidates) | largest rejected rank r* | critical p at r* | BH threshold r*/M × 0.05 | BH rejects |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, fam := range res.R003.BHFamilies {
		b.WriteString(fmt.Sprintf("| %s | %d | %d | %s | %.6f | %d |\n", fam.Name, fam.M, fam.RStar, fmtP(fam.CriticalP), fam.ThresholdAtRStar, fam.PromotedCandidates))
	}
	b.WriteString("\n## R2 sequential spending thresholds (incremental, conservative)\n\n| look n | t=n/400 | incremental alpha threshold |\n| --- | --- | --- |\n")
	for i, n := range res.R003.R2LookNs {
		b.WriteString(fmt.Sprintf("| %d | %.4f | %.6e |\n", n, float64(n)/400, res.R003.R2Thresholds[i]))
	}
	b.WriteString("\nThe incremental threshold alpha(t_n) − alpha(t_prev) is strictly smaller than the cumulative OBF boundary alpha(t_n) (for example at n=250 incremental 0.00759 versus cumulative 0.01317), so it is conservative for type-I error; this is documented per the owner's approval.\n\n")
	b.WriteString("## Null calibration (001a, 001b; 001c BLOCKED)\n")
	for i := range res.R003.NullCalibration {
		nr := res.R003.NullCalibration[i]
		b.WriteString("\n### " + nr.Rule + "\n")
		b.WriteString(renderNullRuleTables(nr.Rule, nr))
		b.WriteString(fmt.Sprintf("\n**%s null gate overall: %s**", nr.Rule, gateWord(nr.Gate.Pass)))
		if !nr.Gate.Pass {
			b.WriteString(" — " + strings.Join(nr.Gate.Failed, "; "))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## Planted pattern (002) by rule\n")
	for i := range res.R003.PlantedPattern {
		rw := res.R003.PlantedPattern[i]
		b.WriteString("\n### " + rw.Rule + " — 002\n\n")
		b.WriteString(renderWorldRuleTable(rw))
		b.WriteString(fmt.Sprintf("\n**%s 002 gate: %s**", rw.Rule, gateWord(rw.Gate.Pass)))
		if !rw.Gate.Pass {
			b.WriteString(" — " + strings.Join(rw.Gate.Failed, "; "))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## Trade-off table\n\n")
	b.WriteString("| rule | null FP 001a | null FP 001b | detection k=0.25 | detection k=0.50 | detection k=1.00 | median trades k=1.00 | clustered detection k=1.00 |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, t := range res.R003.Tradeoff {
		b.WriteString(fmt.Sprintf("| %s | %.4f | %.4f | %.4f | %.4f | %.4f | %s | %.4f |\n",
			t.Rule, t.FalsePromotionA, t.FalsePromotionB, t.Detection025, t.Detection050, t.Detection100, fmtNum(t.MedianTrades100), t.ClusteredDet100))
	}
	b.WriteString("\n## Trivial baselines beside every table\n\n### 001 null baselines\n")
	for _, row := range res.R003.BaselinesNull {
		b.WriteString(fmt.Sprintf("\n#### %s\n\n", row.Name))
		b.WriteString("| n | selection rate | ever[400] | first selection median / p90 / max |\n| --- | --- | --- | --- |\n")
		for _, r := range row.Rows {
			b.WriteString(fmt.Sprintf("| %s | %s | — | — |\n", r.Label, fmtRateNoWilson(r)))
		}
		b.WriteString(fmt.Sprintf("| ever[400] | — | %s | %s / %s / %s |\n", fmtRateNoWilson(row.Ever), fmtNum(row.FirstCrossing.Median), fmtNum(row.FirstCrossing.P90), fmtNum(row.FirstCrossing.Max)))
	}
	b.WriteString("\n### 002 world baselines\n")
	for _, kt := range res.R003.BaselinesWorld {
		b.WriteString(fmt.Sprintf("\n#### k=%.2f\n\n", kt.K))
		b.WriteString(renderBaselineWorldTable(kt.Rows))
	}
	b.WriteString("\n## Rule verdicts (one explicit line per rule; owner decides promotion, no auto-selection)\n\n")
	for _, v := range res.R003.Verdicts {
		b.WriteString("- " + v.Decision + "\n")
	}
	b.WriteString("\n## Notes\n\n")
	b.WriteString("- R0 is the current rule baseline; its expected null failure in 001 is reported as a finding, not hidden.\n")
	b.WriteString("- " + res.R003.TradesGateScope + ".\n")
	b.WriteString("- " + res.R003.ClusteredNote + "\n")
	b.WriteString("- The `trials.jsonl` SHA-256 is recorded in the header for audit; it is never read as an input to R3 or R4.\n")
	b.WriteString("- The BH family for 001 combines 001a+001b candidates (40,000 distinct ids); the family for 002 combines all k candidates (6,000 distinct ids). Candidates from other experiments never enter a family.\n")
	if err := writeReport("003-report.md", b.String()); err != nil {
		return err
	}

	// 000 report.
	b.Reset()
	b.WriteString("# Experiment 000 report — Test the test\n\n")
	b.WriteString("Status: Stage B run complete. This experiment is a wrapper over the exact 001 and 002 samples and adds no extra worlds.\n\n")
	b.WriteString(metaLines(res.Meta))
	b.WriteString(fmt.Sprintf("- Self-test master seeds: %s (each wrapper line maps to the corresponding seeded 001/002 samples).\n", seedsLine(res.Meta.Seeds000)))
	b.WriteString("- 001c is BLOCKED (no episode dataset) and is excluded from the wrapper; no other experiment is blocked on it.\n\n")
	b.WriteString("## Verdict\n\n")
	b.WriteString(fmt.Sprintf("- `broken_valid_count` = **%d** (target 0)\n", res.R000.BrokenValidCount))
	b.WriteString(fmt.Sprintf("- `broken_pass_any_experiment` = **%d** (target 0)\n", res.R000.BrokenPassAnyExperiment))
	b.WriteString(fmt.Sprintf("- `baseline_checks_pass` = **%t**\n", res.R000.BaselineChecksPass))
	if res.R000.Determinism.Performed {
		b.WriteString(fmt.Sprintf("- Determinism re-run identical = **%t**\n", res.R000.Determinism.Identical))
	}
	b.WriteString(fmt.Sprintf("- **000 verdict: %s**\n\n", res.R000.Verdict))
	b.WriteString("## Broken learners\n")
	for _, bl := range res.R000.BrokenLearners {
		b.WriteString(fmt.Sprintf("\n### %s — valid=%t pass001=%t pass002=%t\n\n", bl.Learner, bl.Valid, bl.Pass001, bl.Pass002))
		for _, v := range bl.Null001 {
			b.WriteString(fmt.Sprintf("\n**001 %s**\n\n| evidence n | rate | Wilson 95%% | gate |\n| --- | --- | --- | --- |\n", v.Variant))
			for _, r := range v.Rows {
				b.WriteString(fmt.Sprintf("| %s | %.4f | [%.4f, %.4f] | %s |\n", r.Label, r.Rate, r.WilsonLower, r.WilsonUpper, gateWord(r.CalibrationPass)))
			}
			b.WriteString(fmt.Sprintf("| ever[400] | %.4f | [%.4f, %.4f] | %s |\n", v.Ever.Rate, v.Ever.WilsonLower, v.Ever.WilsonUpper, gateWord(v.Ever.CalibrationPass)))
			b.WriteString(fmt.Sprintf("\n001 %s gate: %s\n", v.Variant, gateWord(v.Gate.Pass)))
		}
		b.WriteString("\n**002**\n\n| k | detection (rate, Wilson 95%) | median trades | median clusters | row gates pass |\n| --- | --- | --- | --- | --- |\n")
		for _, r := range bl.Worlds002 {
			b.WriteString(fmt.Sprintf("| %.2f | %s | %s | %s | %t |\n", r.K, fmtRate(r.Detection), fmtNum(r.MedianTrades), fmtNum(r.MedianClusters), r.Pass))
		}
		b.WriteString(fmt.Sprintf("\n%s 002 gate: %s\n", bl.Learner, gateWord(bl.Pass002)))
		if len(bl.Failed) > 0 {
			b.WriteString("Failed: " + strings.Join(bl.Failed, "; ") + "\n")
		}
	}
	b.WriteString("\n## Baseline presence and sanity checks\n\n| experiment | rule | variant | present | never-enter is zero | detail |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, c := range res.R000.BaselineChecks {
		b.WriteString(fmt.Sprintf("| %s | %s | %s | %t | %t | %s |\n", c.Experiment, c.Rule, c.Variant, c.Present, c.NeverEnterZero, c.Detail))
	}
	b.WriteString("\n## Determinism\n\n")
	d := res.R000.Determinism
	if d.Performed {
		b.WriteString(fmt.Sprintf("- Re-run performed: true; identical result bytes: **%t**\n- Digest 1: `%s`\n- Digest 2: `%s`\n", d.Identical, d.Digest1, d.Digest2))
	} else {
		b.WriteString("- Re-run performed: false (run with `--determinism-check` to execute the full second pass).\n")
	}
	b.WriteString("\n## Notes\n\n")
	b.WriteString("- 000 PASS requires broken_valid_count == 0, broken_pass_any_experiment == 0, all three trivial baselines present in every report, never-enter promotion count 0 on 001 and never-enter detection 0 at every 002 k, and identical result bytes on a deterministic re-run.\n")
	b.WriteString("- The trial line timestamp is wall-clock UTC metadata and is excluded from the deterministic digest.\n")
	if err := writeReport("000-report.md", b.String()); err != nil {
		return err
	}
	return nil
}
