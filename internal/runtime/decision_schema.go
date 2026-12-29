package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
)

// CandidateDecision is the strict structured output for the candidate
// evaluation paper arm (Section 5). It never carries prices, lot sizes,
// leverage, or exchange orders; any unknown field fails closed.
type CandidateDecision struct {
	CandidateID           string   `json:"candidate_id"`
	Action                string   `json:"action"` // "approve", "reject", or "wait"
	Thesis                string   `json:"thesis"`
	CounterEvidence       string   `json:"counter_evidence"`
	InvalidationCondition string   `json:"invalidation_condition"`
	EvidenceFieldIDs      []string `json:"evidence_field_ids"`
	ExpiresAtMS           int64    `json:"expires_at_ms"`
	PredictedWinProb      *float64 `json:"predicted_win_prob,omitempty"`
	ProbAdjustmentRuleID  string   `json:"prob_adjustment_rule_id,omitempty"`
}

// ValidateCandidateDecision decodes and strictly validates a structured model
// decision against the expected candidate ID, known dossier field IDs, and the
// current timestamp. Any missing evidence, expired timestamp, unknown field
// (such as price/qty/leverage), or ungrounded field reference fails closed.
func ValidateCandidateDecision(raw []byte, expectedCandidateID string, allowedFields map[string]bool, nowMS int64) (CandidateDecision, error) {
	var d CandidateDecision
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, errors.New("invalid structured decision JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return d, errors.New("trailing data after decision JSON")
	}
	if d.CandidateID == "" || expectedCandidateID != "" && d.CandidateID != expectedCandidateID {
		return d, errors.New("candidate_id mismatch")
	}
	switch d.Action {
	case "approve", "reject", "wait":
	default:
		return d, errors.New("action must be approve, reject, or wait")
	}
	if strings.TrimSpace(d.Thesis) == "" || len(d.Thesis) > 600 {
		return d, errors.New("thesis required and bounded")
	}
	if strings.TrimSpace(d.CounterEvidence) == "" || len(d.CounterEvidence) > 600 {
		return d, errors.New("counter_evidence required and bounded")
	}
	if strings.TrimSpace(d.InvalidationCondition) == "" || len(d.InvalidationCondition) > 400 {
		return d, errors.New("invalidation_condition required and bounded")
	}
	if len(d.EvidenceFieldIDs) == 0 || len(d.EvidenceFieldIDs) > 32 {
		return d, errors.New("evidence_field_ids required")
	}
	seen := make(map[string]bool, len(d.EvidenceFieldIDs))
	for _, id := range d.EvidenceFieldIDs {
		if id == "" || seen[id] {
			return d, errors.New("empty or duplicate evidence field id")
		}
		if len(allowedFields) > 0 && !allowedFields[id] {
			return d, errors.New("ungrounded evidence field id")
		}
		seen[id] = true
	}
	if d.ExpiresAtMS <= nowMS {
		return d, errors.New("decision expired before execution")
	}
	if d.PredictedWinProb != nil {
		p := *d.PredictedWinProb
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			return d, errors.New("predicted_win_prob out of [0,1]")
		}
		if strings.TrimSpace(d.ProbAdjustmentRuleID) == "" {
			return d, errors.New("prob_adjustment_rule_id required when overriding probability")
		}
	}
	return d, nil
}
