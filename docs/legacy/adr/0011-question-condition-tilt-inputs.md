# 0011: Question: which record feeds the condition score and the tilt rule

- Status: accepted for implementation, owner decision 2026-11-16
- Cards: T20 (landed, pure functions only), #119, #127, T51
- Date: 2026-11-15
- Decided by: owner. This ADR records why the wiring was not guessed.

## Context

`crates/guard/src/condition.rs` and `crates/guard/src/tilt.rs` are complete and
tested (`crates/guard/tests/t20_condition.rs`, 9 checks), and `guard::check`
never calls either. The state card the Trader reads every wake hardcodes
`condition: "good"` (`crates/agent/src/run_loop.rs`), so the model is told it is
fit even after three losses. Issue #127 records this; tonight's work confirmed
it and found that the inputs are not merely unwired, they do not exist:

| Input | Where it is supposed to come from | What exists today |
| --- | --- | --- |
| `slept_minutes` | the Trader's `sleep` tool | nothing is persisted; the `sleep` records are dropped |
| `scorecard_passed` | the setup's scorecard | computed per wake, never stored with an entry |
| `consecutive_losses` | recent episode outcomes | `episodes` table has no rows (T51) |
| `realized_today_micro_usdt` | the income stream | real since #118 |
| tilt `last` outcomes | recent episode outcomes | `episodes` table has no rows (T51) |
| tilt `revenge` zone | the stopped-out episode's entry zone | no zone is stored with a stop |

So there are two questions, and the second one has a trap in it.

## Question 1: which record is the source of a loss streak

1. **The `episodes` table.** T51 makes the core write one row per entry episode
   with `closed_ms`, `pnl_micro_usd` and `side`. This is the design's own record
   and it carries the side the tilt rule needs.
2. **The `fills` table.** Also written by T51. Derives closed trades without any
   episode lifecycle, but carries no notion of a thesis, so "revenge at the same
   zone" has nothing to compare against.
3. **The income stream.** Already read for `realized_today_micro_usdt`. It has no
   prices, no sides and no positions, so it cannot answer either rule alone.

Recommendation: 1, with 2 as a fallback when an episode row is missing, because a
tilt rule that silently turns itself off when the record is thin is worse than
one that reads the fills.

## Question 2: what is `slept_minutes` when the Trader never slept

This is the trap. `ConditionCfg` defaults are `bad_sleep_minutes` and
`medium_sleep_minutes`; the rule is `slept_minutes < bad_sleep_minutes => Bad`,
and `Condition::Bad.size_percent()` is **0**. A Trader that never calls `sleep`,
or whose sleep records were never persisted (today's state), scores **Bad
forever** and, once the wiring lands, cannot enter a trade at all. The demo gate
would fail on the first wake for a reason that has nothing to do with the market.

Options:

1. **Persist sleep as a session row** (`sessions.started_ms/ended_ms` already
   exist) and score from it. An agent that does not sleep scores Bad, which is
   the rule as written: the design expects the Trader to take breaks.
2. **Treat unknown sleep as good** until the first session row exists. Entries
   continue; the penalty starts once there is something to penalise.
3. **Make sleep a hard requirement**: refuse to start a run whose config expects
   sleep records and whose ledger has none. Loud, but it blocks the demo gate
   until the Trader's cadence is proven.

Recommendation: 1 plus 3, with the "unknown" state visible in the state card
(`sleep: unknown`) rather than silently good, so the model and the owner can see
which rule is actually running. Option 2 hides a missing input behind a passing
score, which is the same defect #104 had with the cost panel's zeros.

## Third question, cheaper: who sets the state card's condition

Until the guard enforces the bucket, the state card should print the measured
bucket and mark the unenforced part, for example
`condition medium (not enforced: tilt)`. Printing `good` while three losses sit
in the ledger is the one thing that must not continue either way.

## Decision (owner, 2026-11-16)

Recorded by the lead from the owner's written decision. These decisions are
binding for #127.

1. **Loss streak comes from `episodes`.** Closed episode rows are the source.
   When the episode table has no closed rows for the window, the reader falls
   back to `fills` and names that fallback in the reason codes. Never a silent
   zero.
2. **Sleep is persisted as session rows.** Every `sleep` tool call writes one
   `sessions` row: `started_ms` is the request time, `ended_ms` is the start
   plus the effective duration, and `reason` is `sleep`. `slept_minutes` is the
   overlap of those rows with the last 24 hours. If there is no session row in
   the window, sleep is **unknown**, not zero: new entries are denied with
   `condition_unknown` until a sleep record exists. The owner chose fail-closed
   here.
3. **Scorecard is not measured yet.** There is no per-entry scorecard source.
   The state card prints `scorecard: not measured`, and the scorecard sub-rule
   is not enforced. It must not be replaced by a passing default. A later card
   may add the source and then enforce it.
4. **The state card shows the measurement.** `good`, `medium`, `bad` or
   `unknown`, with reason codes. While a sub-rule is not enforced the card says
   `(not enforced)`; that marker disappears when the guard denies on it.
5. **Tilt reads the same records.** The cooldown uses the recent closed-episode
   outcomes. The revenge zone is the entry-to-stop range of the stopped-out
   episode, read from its entry and stop orders; if either price is missing, no
   revenge label is applied and the limitation is visible.

## Consequences

#127 is split into three small changes:

- **127a — measure and display.** Persist sleep, read episodes and sleep, and
  print the measured condition with `(not enforced)`. No entry is denied yet.
- **127b — enforce.** Add the condition and tilt verdict to `Guard::admit`;
  deny unknown sleep, a bad condition and an active cooldown. Keep every exit
  and position-management action unconditional.
- **127c — remaining inputs.** Scorecard source, revenge zone from the episode's
  orders, and the three-stop regression test.

ADR 0005 still holds in every step: reducing risk is never blocked.
