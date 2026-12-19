// This file defines the structured, deterministic results written to
// docs/lab/results/*.json and rendered into the markdown reports.
package lab

import "sort"

type Meta struct {
	Commit              string   `json:"commit"`
	Command             string   `json:"command"`
	TrialsSHA256        string   `json:"trials_sha256"`
	DeterministicDigest string   `json:"deterministic_digest"`
	Seeds001            []uint64 `json:"seeds_001"`
	Seeds002            []uint64 `json:"seeds_002"`
	Seeds003            []uint64 `json:"seeds_003"`
	Seeds000            []uint64 `json:"seeds_000"`
}

type GateVerdict struct {
	Pass   bool     `json:"pass"`
	Failed []string `json:"failed,omitempty"`
}

type GateCheck struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

type FirstCrossing struct {
	Count  int     `json:"count"`
	Median float64 `json:"median"`
	P90    float64 `json:"p90"`
	Max    float64 `json:"max"`
}

type RowRate struct {
	Label           string  `json:"label"`
	Count           int     `json:"count"`
	Total           int     `json:"total"`
	Rate            float64 `json:"rate"`
	WilsonLower     float64 `json:"wilson_lower"`
	WilsonUpper     float64 `json:"wilson_upper"`
	CalibrationPass bool    `json:"calibration_pass"`
	DiffOnlyCount   int     `json:"diff_only_count"`
	DiffOnlyRate    float64 `json:"diff_only_rate"`
	InPosCount      int     `json:"in_pos_count"`
	InPosRate       float64 `json:"in_pos_rate"`
	InPosApplicable bool    `json:"in_pos_applicable"`
}

func newRowRate(label string, count, total int) RowRate {
	rate := 0.0
	if total > 0 {
		rate = float64(count) / float64(total)
	}
	lo, hi := Wilson95(count, total)
	return RowRate{
		Label:           label,
		Count:           count,
		Total:           total,
		Rate:            rate,
		WilsonLower:     lo,
		WilsonUpper:     hi,
		CalibrationPass: lo <= 0.05 && hi <= 0.065,
	}
}

func newReportRow(label string, count, total, diffOnlyCount, inPosCount int, inPosApplicable bool) RowRate {
	r := newRowRate(label, count, total)
	r.DiffOnlyCount = diffOnlyCount
	if total > 0 {
		r.DiffOnlyRate = float64(diffOnlyCount) / float64(total)
		r.InPosRate = float64(inPosCount) / float64(total)
	}
	r.InPosCount = inPosCount
	r.InPosApplicable = inPosApplicable
	return r
}

func firstCrossing(indices []int) FirstCrossing {
	if len(indices) == 0 {
		return FirstCrossing{Count: 0, Median: -1, P90: -1, Max: -1}
	}
	xs := append([]int(nil), indices...)
	sort.Ints(xs)
	med, _ := medianSorted(sortedIntsToFloats(xs))
	p90, _ := quantileSorted(sortedIntsToFloats(xs), 0.90)
	return FirstCrossing{
		Count:  len(xs),
		Median: med,
		P90:    p90,
		Max:    float64(xs[len(xs)-1]),
	}
}

func medianInts(xs []int) float64 {
	if len(xs) == 0 {
		return -1
	}
	s := append([]int(nil), xs...)
	sort.Ints(s)
	v, _ := medianSorted(sortedIntsToFloats(s))
	return v
}

// 001 results -------------------------------------------------------------

type BaselineNullRow struct {
	Name          string        `json:"name"`
	Rows          []RowRate     `json:"rows"`
	Ever          RowRate       `json:"ever"`
	FirstCrossing FirstCrossing `json:"first_crossing"`
}

type VariantResult001 struct {
	Variant       string            `json:"variant"`
	Blocked       bool              `json:"blocked"`
	BlockedReason string            `json:"blocked_reason,omitempty"`
	R0Rows        []RowRate         `json:"r0_rows"`
	R0Ever        RowRate           `json:"r0_ever"`
	FirstCrossing FirstCrossing     `json:"first_crossing"`
	Baselines     []BaselineNullRow `json:"baselines"`
	Gate          GateVerdict       `json:"gate"`
}

type Results001 struct {
	Rule     string             `json:"rule"`
	Variants []VariantResult001 `json:"variants"`
	Verdict  string             `json:"verdict"`
}

// 002 results -------------------------------------------------------------

type BaselineWorldRow struct {
	Name                      string  `json:"name"`
	Detection                 RowRate `json:"detection"`
	MedianTradesToSelection   float64 `json:"median_trades_to_selection"`
	MedianClustersToSelection float64 `json:"median_clusters_to_selection"`
	MeanNetRSelected          float64 `json:"mean_net_r_selected"`
	SelectedEpisodes          int     `json:"selected_episodes"`
}

type WorldKResult struct {
	K                       float64            `json:"k"`
	KLabel                  string             `json:"k_label"`
	Worlds                  int                `json:"worlds"`
	Attempts                int                `json:"attempts"`
	Rejected                int                `json:"rejected"`
	Detection               RowRate            `json:"detection"`
	MedianTrades            float64            `json:"median_trades"`
	MedianClusters          float64            `json:"median_clusters"`
	ClusteredDetection      RowRate            `json:"clustered_detection"`
	ClusteredMedianClusters float64            `json:"clustered_median_clusters"`
	Baselines               []BaselineWorldRow `json:"baselines"`
	Gates                   []GateCheck        `json:"gates"`
}

type Results002 struct {
	Rule       string         `json:"rule"`
	Rows       []WorldKResult `json:"rows"`
	GateChecks []GateCheck    `json:"gate_checks"`
	Gate       GateVerdict    `json:"gate"`
	TradesGate string         `json:"trades_gate_scope"`
}

// 003 results -------------------------------------------------------------

type RuleNullVariant struct {
	Variant       string        `json:"variant"`
	Blocked       bool          `json:"blocked"`
	BlockedReason string        `json:"blocked_reason,omitempty"`
	Rows          []RowRate     `json:"rows"`
	Ever          RowRate       `json:"ever"`
	FirstCrossing FirstCrossing `json:"first_crossing"`
	Gate          GateVerdict   `json:"gate"`
}

type RuleNullResult struct {
	Rule     string            `json:"rule"`
	Variants []RuleNullVariant `json:"variants"`
	Gate     GateVerdict       `json:"gate"`
}

type RuleKResult struct {
	K                       float64     `json:"k"`
	KLabel                  string      `json:"k_label"`
	Detection               RowRate     `json:"detection"`
	MedianTrades            float64     `json:"median_trades"`
	MedianClusters          float64     `json:"median_clusters"`
	ClusteredDetection      RowRate     `json:"clustered_detection"`
	ClusteredMedianClusters float64     `json:"clustered_median_clusters"`
	Gates                   []GateCheck `json:"gates"`
	ReversalFlag            bool        `json:"reversal_flag"`
}

type RuleWorldResult struct {
	Rule       string        `json:"rule"`
	Rows       []RuleKResult `json:"rows"`
	GateChecks []GateCheck   `json:"gate_checks"`
	Gate       GateVerdict   `json:"gate"`
}

type BHFamilyInfo struct {
	Name               string  `json:"name"`
	M                  int     `json:"m"`
	RStar              int     `json:"r_star"`
	CriticalP          float64 `json:"critical_p"`
	ThresholdAtRStar   float64 `json:"threshold_at_r_star"`
	PromotedCandidates int     `json:"promoted_candidates"`
}

type TradeoffRow struct {
	Rule            string  `json:"rule"`
	FalsePromotionA float64 `json:"false_promotion_001a"`
	FalsePromotionB float64 `json:"false_promotion_001b"`
	Detection025    float64 `json:"detection_k025"`
	Detection050    float64 `json:"detection_k050"`
	Detection100    float64 `json:"detection_k100"`
	MedianTrades100 float64 `json:"median_trades_k100"`
	ClusteredDet100 float64 `json:"clustered_detection_k100"`
}

type KBaselineTable struct {
	K    float64            `json:"k"`
	Rows []BaselineWorldRow `json:"rows"`
}

type RuleVerdict struct {
	Rule          string   `json:"rule"`
	NullGatePass  bool     `json:"null_gate_pass"`
	WorldGatePass bool     `json:"world_gate_pass"`
	OverallPass   bool     `json:"overall_pass"`
	Failed        []string `json:"failed,omitempty"`
	Decision      string   `json:"decision"`
}

type Results003 struct {
	Rules           []string          `json:"rules"`
	NullCalibration []RuleNullResult  `json:"null_calibration"`
	PlantedPattern  []RuleWorldResult `json:"planted_pattern"`
	BHFamilies      []BHFamilyInfo    `json:"bh_families"`
	BaselinesNull   []BaselineNullRow `json:"baselines_null"`
	BaselinesWorld  []KBaselineTable  `json:"baselines_world"`
	Tradeoff        []TradeoffRow     `json:"tradeoff"`
	Verdicts        []RuleVerdict     `json:"verdicts"`
	TradesGateScope string            `json:"trades_gate_scope"`
	ClusteredNote   string            `json:"clustered_note"`
	R2Thresholds    []float64         `json:"r2_incremental_thresholds"`
	R2LookNs        []int             `json:"r2_look_ns"`
}

// 000 results -------------------------------------------------------------

type BrokenNullRow struct {
	Variant       string        `json:"variant"`
	Rows          []RowRate     `json:"rows"`
	Ever          RowRate       `json:"ever"`
	FirstCrossing FirstCrossing `json:"first_crossing"`
	Gate          GateVerdict   `json:"gate"`
}

type BrokenWorldRow struct {
	K              float64     `json:"k"`
	Detection      RowRate     `json:"detection"`
	MedianTrades   float64     `json:"median_trades"`
	MedianClusters float64     `json:"median_clusters"`
	Gates          []GateCheck `json:"gates"`
	Pass           bool        `json:"pass"`
}

type BrokenLearnerResult struct {
	Learner   string           `json:"learner"`
	Null001   []BrokenNullRow  `json:"null_001"`
	Worlds002 []BrokenWorldRow `json:"worlds_002"`
	Pass001   bool             `json:"pass_001"`
	Pass002   bool             `json:"pass_002"`
	Valid     bool             `json:"valid"`
	Failed    []string         `json:"failed,omitempty"`
}

type BaselinePresence struct {
	Experiment     string `json:"experiment"`
	Rule           string `json:"rule"`
	Variant        string `json:"variant"`
	Present        bool   `json:"present"`
	NeverEnterZero bool   `json:"never_enter_zero"`
	Detail         string `json:"detail"`
}

type DeterminismCheck struct {
	Performed bool   `json:"performed"`
	Identical bool   `json:"identical"`
	Digest1   string `json:"digest1"`
	Digest2   string `json:"digest2"`
}

type Results000 struct {
	BrokenLearners          []BrokenLearnerResult `json:"broken_learners"`
	BrokenValidCount        int                   `json:"broken_valid_count"`
	BrokenPassAnyExperiment int                   `json:"broken_pass_any_experiment"`
	BaselineChecks          []BaselinePresence    `json:"baseline_checks"`
	BaselineChecksPass      bool                  `json:"baseline_checks_pass"`
	Determinism             DeterminismCheck      `json:"determinism"`
	Gate                    GateVerdict           `json:"gate"`
	Verdict                 string                `json:"verdict"`
}

// Packaged result with metadata.
type StageBResults struct {
	Meta Meta       `json:"meta"`
	R000 Results000 `json:"results_000"`
	R001 Results001 `json:"results_001"`
	R002 Results002 `json:"results_002"`
	R003 Results003 `json:"results_003"`
}
