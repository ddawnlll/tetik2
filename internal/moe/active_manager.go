package moe

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
)

// ManagementAction enumerates bounded active-management actions an LLM
// (DeepSeek V4.1 Flash or Muse Ember 1.1 Max) may propose inside the hybrid
// Steward/FinPos pattern: the model drives opportunity discovery, thesis,
// exit-policy selection, risk reduction, and thesis invalidation, while the
// invariant mechanical core enforces stops, brackets, and risk ceilings.
type ManagementAction string

const (
	ActionOpenOpportunity   ManagementAction = "open_opportunity"
	ActionHold              ManagementAction = "hold"
	ActionTightenStopToBE   ManagementAction = "tighten_stop_to_be"
	ActionTightenStopTrail  ManagementAction = "tighten_stop_trail"
	ActionScaleOutPartial   ManagementAction = "scale_out_partial"
	ActionReduceExposure    ManagementAction = "reduce_exposure"
	ActionInvalidateClose   ManagementAction = "invalidate_and_close"
	ActionWait              ManagementAction = "wait"
	ActionProposeHypothesis ManagementAction = "propose_hypothesis"
)

// AllowedBracketPolicy enumerates deterministic mechanical exit policies the
// model may assign (never unconstrained naked holding).
type AllowedBracketPolicy string

const (
	BracketFixed2R      AllowedBracketPolicy = "fixed_2r"
	BracketFixed3R      AllowedBracketPolicy = "fixed_3r"
	BracketATRTrail25   AllowedBracketPolicy = "atr_trail_2.5"
	BracketATRTrail30   AllowedBracketPolicy = "atr_trail_3.0"
	BracketEMA21Trail   AllowedBracketPolicy = "ema21_trail"
	BracketPartial3REMA AllowedBracketPolicy = "partial_3r_ema"
)

// ResearchHypothesis captures an optional falsifiable strategy/rule proposal
// discovered by the LLM during reasoning. It goes ONLY to the offline research
// queue — NEVER straight into live trading rules.
type ResearchHypothesis struct {
	Statement              string `json:"statement"`
	Scope                  string `json:"scope"`
	Metric                 string `json:"metric"`
	FalsificationCondition string `json:"falsification_condition"`
}

// ExpertAction is the structured output for the unlocked MoE Trader agent
// (prompts/schemas/moe_decision.json). Notice it intentionally omits raw
// leverage overrides and stop-widening authority.
type ExpertAction struct {
	Action                ManagementAction     `json:"action"`
	Expert                ExpertID             `json:"expert"`
	Symbol                string               `json:"symbol"`
	Side                  string               `json:"side"` // "long", "short", or "none"
	BracketPolicy         AllowedBracketPolicy `json:"bracket_policy"`
	RiskScalePct          *int                 `json:"risk_scale_pct"` // 10..100 (scale DOWN only, never > 100% of allocated risk)
	ProposedStopTicks     *int64               `json:"proposed_stop_ticks"`
	Thesis                string               `json:"thesis"`
	CounterEvidence       string               `json:"counter_evidence"`
	InvalidationCondition string               `json:"invalidation_condition"`
	EvidenceFieldIDs      []string             `json:"evidence_field_ids"`
	ExpiresAtMS           int64                `json:"expires_at_ms"`
	Hypothesis            *ResearchHypothesis  `json:"hypothesis"`
}

// PositionGuardContext supplies the invariant core's current authoritative
// position state for strict validation of proposed LLM management actions.
type PositionGuardContext struct {
	NowMS        int64
	HasPosition  bool
	Side         int64 // +1 long, -1 short
	EntryTicks   int64
	CurrentStop  int64
	MarkTicks    int64
	Lots         int64
	AllowedSyms  map[string]bool
	AllowedField map[string]bool
}

// ValidateExpertAction strictly validates an LLM ExpertAction against the
// invariant core's safety rules:
//   - No unknown fields (prevents smuggling leverage/override fields).
//   - Stop updates may ONLY tighten toward profit/breakeven — NEVER widen.
//   - RiskScalePct may ONLY scale down (10..100), never amplify risk above the
//     code-allocated risk budget.
//   - Scale-out partial requires >= 3 lots.
//   - Research hypotheses never mutate live execution directly.
func ValidateExpertAction(raw []byte, g PositionGuardContext) (ExpertAction, error) {
	var a ExpertAction
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return a, errors.New("invalid moe action JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return a, errors.New("trailing data after moe action JSON")
	}
	if a.ExpiresAtMS <= g.NowMS {
		return a, errors.New("moe action expired")
	}
	if strings.TrimSpace(a.Thesis) == "" || len(a.Thesis) > 800 {
		return a, errors.New("thesis required and bounded")
	}
	if strings.TrimSpace(a.CounterEvidence) == "" || len(a.CounterEvidence) > 800 {
		return a, errors.New("counter_evidence required and bounded")
	}
	if strings.TrimSpace(a.InvalidationCondition) == "" || len(a.InvalidationCondition) > 500 {
		return a, errors.New("invalidation_condition required and bounded")
	}
	if len(a.EvidenceFieldIDs) == 0 || len(a.EvidenceFieldIDs) > 32 {
		return a, errors.New("evidence_field_ids required")
	}
	seen := make(map[string]bool, len(a.EvidenceFieldIDs))
	for _, id := range a.EvidenceFieldIDs {
		if id == "" || seen[id] {
			return a, errors.New("empty or duplicate evidence field id")
		}
		if len(g.AllowedField) > 0 && !g.AllowedField[id] {
			return a, errors.New("ungrounded evidence field id")
		}
		seen[id] = true
	}

	switch a.BracketPolicy {
	case BracketFixed2R, BracketFixed3R, BracketATRTrail25, BracketATRTrail30, BracketEMA21Trail, BracketPartial3REMA:
	default:
		return a, errors.New("unsupported bracket_policy")
	}
	if a.RiskScalePct != nil && (*a.RiskScalePct < 10 || *a.RiskScalePct > 100) {
		return a, errors.New("risk_scale_pct must be inside [10, 100] (cannot amplify allocated risk)")
	}

	switch a.Action {
	case ActionOpenOpportunity:
		if a.Side != "long" && a.Side != "short" {
			return a, errors.New("open_opportunity requires side long or short")
		}
		if a.Symbol == "" || (len(g.AllowedSyms) > 0 && !g.AllowedSyms[a.Symbol]) {
			return a, errors.New("symbol not in authorized universe")
		}
		validExpert := false
		for _, e := range AllExperts {
			if a.Expert == e {
				validExpert = true
				break
			}
		}
		if !validExpert {
			return a, errors.New("unknown expert id")
		}
	case ActionWait, ActionProposeHypothesis:
		if a.Action == ActionProposeHypothesis && a.Hypothesis == nil {
			return a, errors.New("propose_hypothesis requires hypothesis payload")
		}
		if a.Hypothesis != nil {
			if strings.TrimSpace(a.Hypothesis.Statement) == "" || strings.TrimSpace(a.Hypothesis.FalsificationCondition) == "" {
				return a, errors.New("hypothesis requires statement and falsification_condition")
			}
		}
	case ActionHold, ActionReduceExposure, ActionInvalidateClose:
		if !g.HasPosition {
			return a, errors.New("position required for management action")
		}
	case ActionScaleOutPartial:
		if !g.HasPosition {
			return a, errors.New("position required for scale_out_partial")
		}
		if g.Lots < 3 {
			return a, errors.New("scale_out_partial requires at least 3 lots")
		}
	case ActionTightenStopToBE:
		if !g.HasPosition || g.EntryTicks <= 0 || g.MarkTicks <= 0 {
			return a, errors.New("open position with entry and mark required")
		}
		if g.Side == 1 && (g.EntryTicks >= g.MarkTicks || (g.CurrentStop > 0 && g.EntryTicks < g.CurrentStop)) {
			return a, errors.New("breakeven stop would widen or cross mark")
		}
		if g.Side == -1 && (g.EntryTicks <= g.MarkTicks || (g.CurrentStop > 0 && g.EntryTicks > g.CurrentStop)) {
			return a, errors.New("breakeven stop would widen or cross mark")
		}
	case ActionTightenStopTrail:
		if !g.HasPosition || a.ProposedStopTicks == nil || *a.ProposedStopTicks <= 0 || g.MarkTicks <= 0 {
			return a, errors.New("proposed_stop_ticks required for tighten_stop_trail")
		}
		p := *a.ProposedStopTicks
		if g.Side == 1 && (p >= g.MarkTicks || (g.CurrentStop > 0 && p < g.CurrentStop)) {
			return a, errors.New("trailing stop would widen or cross mark")
		}
		if g.Side == -1 && (p <= g.MarkTicks || (g.CurrentStop > 0 && p > g.CurrentStop)) {
			return a, errors.New("trailing stop would widen or cross mark")
		}
	default:
		return a, errors.New("unknown moe action")
	}
	return a, nil
}

// ResolveOrFallback returns the validated LLM action, or a deterministic
// mechanical fallback (`hold` if a position is open, `wait` if flat) so a slow,
// truncated, or invalid LLM turn never leaves exposure unmanaged or blocks
// mechanical bracket protection (Steward invariant-core pattern).
func ResolveOrFallback(raw []byte, err error, g PositionGuardContext) (ExpertAction, bool) {
	if err == nil && len(raw) > 0 {
		if a, verr := ValidateExpertAction(raw, g); verr == nil {
			return a, false
		}
	}
	act := ActionWait
	if g.HasPosition {
		act = ActionHold
	}
	return ExpertAction{
		Action:                act,
		BracketPolicy:         BracketFixed3R,
		Thesis:                "fallback to invariant mechanical bracket",
		CounterEvidence:       "llm output unavailable or failed validation",
		InvalidationCondition: "mechanical stop or time exit",
		EvidenceFieldIDs:      []string{"mechanical_fallback"},
		ExpiresAtMS:           math.MaxInt64,
	}, true
}
