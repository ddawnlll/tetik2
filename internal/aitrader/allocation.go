package aitrader

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Allocation tools accept only flat objects and one level of named weights.
// Reject duplicate and case-aliased keys before decoding into a Go struct.
func allocationFields(raw string, weights, commit bool) (map[string]bool, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("allocation object required")
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || key == "" || seen[key] {
			return nil, errors.New("invalid or duplicate allocation field")
		}
		seen[key] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil || string(value) == "null" {
			return nil, errors.New("invalid allocation value")
		}
		if weights {
			continue
		}
		switch key {
		case "expert_weights", "direct_tilts":
			if _, err := allocationFields(string(value), true, false); err != nil {
				return nil, err
			}
		case "cash_pct", "target_gross", "stop_loss_pct":
		case "thesis", "risk_plan", "next_wake_hours", "confidence":
			if !commit {
				return nil, fmt.Errorf("unexpected preview field %q", key)
			}
		default:
			return nil, fmt.Errorf("unknown allocation field %q", key)
		}
	}
	return seen, nil
}

func decodeAllocation(raw string, in TurnInput, commit bool) (Decision, error) {
	var d Decision
	if len(raw) > 32*1024 || !json.Valid([]byte(raw)) {
		return d, errors.New("invalid allocation JSON")
	}
	fields, err := allocationFields(raw, false, commit)
	if err != nil {
		return d, err
	}
	if !fields["expert_weights"] || !fields["target_gross"] || !fields["cash_pct"] {
		return d, errors.New("expert_weights, cash_pct and target_gross required")
	}
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return Decision{}, err
	}
	if fields["stop_loss_pct"] && d.StopLossPct == 0 {
		return Decision{}, errors.New("explicit stop must be 0.08..0.20")
	}
	if err := validateProposal(d, in); err != nil {
		return Decision{}, err
	}
	if commit && (len(d.Thesis) > 4096 || len(d.RiskPlan) > 4096 || strings.TrimSpace(d.Thesis) == "" || strings.TrimSpace(d.RiskPlan) == "") {
		return Decision{}, errors.New("incomplete decision")
	}
	return sanitizeDecision(d, in), nil
}
