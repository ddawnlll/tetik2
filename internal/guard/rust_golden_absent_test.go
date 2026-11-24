package guard

import "testing"

// TestRustGoldenAbsentRefusals tracks every Rust trade refusal that has no Go
// production entry point yet. These tests intentionally fail with "absent"
// rather than skipping silently so parity gaps stay visible.
func TestRustGoldenAbsentRefusals(t *testing.T) {
	g := loadRefusalsGolden(t)

	t.Run("tilt_cooldown_entry_gate", func(t *testing.T) {
		t.Fatalf("absent: Go has guard.ScoreTilt but does not wire tilt_cooldown into Gate.Admit or a Trader entry loop (Rust: crates/agent/src/tools/action.rs:1194-1199)")
	})

	t.Run("condition_bad_entry_gate", func(t *testing.T) {
		t.Fatalf("absent: Go has guard.ScoreCondition but does not wire condition_bad into a Trader entry loop (Rust: crates/agent/src/tools/action.rs:1181-1186)")
	})

	t.Run("condition_unavailable_entry_gate", func(t *testing.T) {
		t.Fatalf("absent: Go has no ledger-backed condition_unavailable entry gate (Rust: crates/agent/src/tools/action.rs:1165,1178,1191)")
	})

	for _, tc := range g.ConditionMediumQtyCases {
		if !tc.ExpectedAllowed {
			t.Run("condition_medium_qty_too_small/"+tc.Name, func(t *testing.T) {
				t.Fatalf("absent: Go has no Condition::Medium qty-halving entry gate returning %q for qty_lots=%d (Rust: crates/agent/src/tools/action.rs:1141-1147)",
					tc.ExpectedClause, tc.RequestedLots)
			})
		}
	}

	t.Run("chased_entry", func(t *testing.T) {
		t.Fatalf("absent: chased_entry is not a gate refusal in Rust tetik@5a54282 (CauseTag::ChasedEntry in crates/ledger/src/episodes.rs:100; ADR 0008 open question, no gate) and absent in Go")
	})

	agentRefusals := []struct {
		code string
		loc  string
	}{
		{"preflight_required", "crates/agent/src/tools/action.rs:1713,1870"},
		{"thesis_required", "crates/agent/src/tools/action.rs:1720"},
		{"thesis_unanswered", "crates/agent/src/tools/action.rs:1731"},
		{"client_id_invalid", "crates/agent/src/tools/action.rs:1877,1971"},
		{"qty_exceeds_position", "crates/agent/src/tools/action.rs:2274"},
		{"account_unavailable", "crates/agent/src/tools/action.rs:1106"},
		{"state_version_required", "crates/agent/src/tools/preflight.rs:162"},
		{"stale_state_version", "crates/agent/src/tools/preflight.rs:167,action.rs:1622"},
		{"level_id_required", "crates/agent/src/tools/preflight.rs:362,392"},
		{"level_unknown", "crates/agent/src/tools/preflight.rs:395"},
		{"preflight_store_unavailable", "crates/agent/src/tools/preflight.rs:300"},
		{"dossier_unavailable", "crates/agent/src/tools/mod.rs:25"},
	}
	for _, r := range agentRefusals {
		t.Run("agent_tools/"+r.code, func(t *testing.T) {
			t.Fatalf("absent: agent Trader tool loop is not ported in Go; %s has no Go production entry point (Rust: %s)", r.code, r.loc)
		})
	}

	execRefusals := []struct {
		code string
		loc  string
	}{
		{"post_only_unsupported", "crates/exec/src/lib.rs:150"},
		{"post_only_rejected_5022", "crates/exec/src/sim_exchange.rs:350"},
		{"position_unprotected", "crates/exec/src/protect.rs:170,188,195"},
		{"protection_deadline_slow", "crates/exec/src/protect.rs:110"},
	}
	for _, r := range execRefusals {
		t.Run("exec/"+r.code, func(t *testing.T) {
			t.Fatalf("absent: full exec / signed demo entry loop is not ported in Go; %s has no parity entry point (Rust: %s)", r.code, r.loc)
		})
	}
}
