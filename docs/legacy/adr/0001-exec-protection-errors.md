# 0001 — Two new `ExecError` variants for protection failures

- Status: proposed, owner may veto
- Card: T17 (exec: orders, algo orders, protection)
- Date: 2026-11-14

## Context

T17's card lists three files to touch: `crates/exec/src/orders.rs`, `algo.rs` and
`protect.rs`. Its interface returns `crate::Result<()>`, so every failure has to be
an `ExecError` variant, and `ExecError` lives in `crates/exec/src/lib.rs`.

Two of T17's outcomes cannot be expressed with today's variants:

1. **The position was closed because the stop could not be placed.** The design
   (Executor §3, "Koruma") says: place the stop, and if placement fails twice,
   close at market and alert. The caller — the agent loop and the Telegram
   bridge — must distinguish "we closed your position for safety" from an
   ordinary rejection, because only the first one is an emergency that has to
   reach the owner's phone.
2. **The protection deadline was missed.** `[exec] protect_deadline_ms=2000` is
   a promise measured in seconds; a run that took 2.4 s must be visible as a
   timing failure, not silently folded into "account state mismatch".

Mapping both onto `ExecError::StateMismatch(String)` would force string matching
on the agent side, which is exactly the failure mode the tool-result and
telemetry rules exist to avoid.

## Decision

Add two variants to `ExecError`, both carrying a human-readable message:

```rust
/// The position was left unprotected: the stop could not be placed.
#[error("position unprotected: {0}")]
Unprotected(String),
/// Protection or another deadline was missed.
#[error("deadline missed: {0}")]
Slow(String),
```

The change is additive: no existing variant is renamed, no existing match arm in
the workspace becomes invalid, and T16's behaviour is unchanged.

## Consequences

- `protect.rs` can fail closed with a typed signal, and T28/T33 can route
  `Unprotected` to the alarm path without inspecting strings.
- `lib.rs` is touched by a card that does not list it. That is the point of this
  ADR: the card file list was written before the failure taxonomy existed.
- If the owner prefers, the alternative is to widen T17's file list to include
  `lib.rs` and keep this ADR as the reason. Either way the enum, not the file
  list, should decide what an error can say.
