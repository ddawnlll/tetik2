# docs/TASKS.md — Shadow MVP card index

`AGENTS.md` is the rulebook. This file only records the Shadow MVP cards, their
file ownership and the "done when" command. A card owns the files it lists; two
cards never edit the same file at the same time.

## Lane map

| Card | Title | Owner | Branch |
| --- | --- | --- | --- |
| S01 | Exec capability boundary: `signed` feature | coordinator | `shadow/base` |
| S02 | `paper`: deterministic paper exchange, fees, funding, durability | shadow-runtime | `shadow/a-paper` |
| S03 | `tetik-shadow`: real feed + real LLM + guard + paper execution | shadow-runtime | `shadow/a-paper` |
| S04 | Trade record: episodes, orders and fills written from the order path (#132) | trade-record | `shadow/b-record` |
| S05 | Gate runner `deploy/gate.sh` (#133), shadow unit, runbook | gate-safety | `shadow/c-gate` |
| S06 | PR #135 halt/resume/restart verification | gate-safety | `shadow/c-gate` |
| S07 | Kasa shadow view: feed health, decisions, PnL, resources | coordinator | `shadow/integration` |
| S08 | Safety acceptance matrix (P0-D) | coordinator | `shadow/integration` |

## S01 — Exec capability boundary

Files: `Cargo.toml`, `crates/exec/Cargo.toml`, `crates/exec/src/lib.rs`,
`crates/exec/src/sim_exchange.rs`, `crates/exec/tests/t16_signer.rs`,
`crates/exec/tests/t21_doctor.rs`, `crates/exec/tests/t47_maker.rs`,
`bins/*/Cargo.toml`.

Done when: `cargo check -p exec --no-default-features` and
`cargo check -p exec --all-features` both pass, and a shadow build has no
`exec::Rest` symbol.

## S02 — `paper` crate

Files: `crates/paper/**`.

Public surface, frozen so S03 can be written against it:

```rust
pub struct PaperLimits {          // Copy
    pub starting_balance_micro_usdt: i64,
    pub max_risk_micro_usdt: i64,
    pub max_leverage: i64,
    pub maker_bps: i64,
    pub taker_bps: i64,
    pub slippage_ticks: i64,
    pub maintenance_margin_bps: i64,
}
impl PaperLimits { pub fn shadow() -> Self; }

pub struct PaperExchange { /* interior mutability */ }
impl PaperExchange {
    pub fn new(limits: PaperLimits) -> Self;
    pub fn limits(&self) -> PaperLimits;
    pub fn set_mark(&self, price: Price);
    pub fn on_candle(&self, candle: SimCandle) -> Vec<PaperEvent>;
    pub fn apply_funding(&self, rate_micro: i64, at: Timestamp) -> Option<PaperEvent>;
    pub fn equity_micro_usdt(&self) -> i64;
    pub fn wallet_micro_usdt(&self) -> i64;
    pub fn realized_pnl_micro_usdt(&self) -> i64;
    pub fn fees_paid_micro_usdt(&self) -> i64;
    pub fn funding_micro_usdt(&self) -> i64;
    pub fn position(&self) -> Option<PaperPosition>;
    pub fn state(&self) -> PaperState;
    pub fn restore(limits: PaperLimits, state: PaperState) -> Result<Self, PaperError>;
}
impl exec::Exchange for PaperExchange { /* all five methods */ }

pub enum PaperEvent {
    Fill(PaperFill), Position(PaperPositionEvent), Balance(i64),
    Funding(FundingCharge), Rejected { client_id: ClientId, reason: PaperError },
    Liquidated(Liquidation),
}
pub struct PaperFill { client_id, exchange_id, side, qty, price, fee_micro_usdt,
                       maker: bool, kind: FillKind, realized_pnl_micro_usdt, at }
pub struct EntryPlan { side, entry, stop, leverage, qty, notional_micro_usdt,
                       margin_micro_usdt, planned_risk_micro_usdt, planned_r_ticks }
pub fn plan_entry(limits: PaperLimits, equity_micro_usdt: i64, side: Side,
                  entry: Price, stop: Price, leverage: i64) -> Result<EntryPlan, PaperError>;
pub fn realized_r(pnl_micro_usdt: i64, planned_risk_micro_usdt: i64) -> f64;
```

Rules: stop-first inside one candle; maker-only fills strictly through;
fees round up to the micro-USDT so a cost is never understated; duplicate
`client_id` never fills twice; wallet = start + realized - fees - funding; a
restart with an open position keeps the position, the resting orders and the
equity.

Done when: `cargo test -p paper` passes, including a same-candle SL+TP case, a
partial/duplicate fill case and a restore-with-open-position case.

## S03 — `tetik-shadow` binary

Files: `bins/tetik-shadow/**`, `Cargo.toml` (only to add the bin's package, if
needed).

Composition: `feed::run_market` (public streams) → frames/dossier → `agent` run
loop with the real `llm::OpenAiClient` → `GuardedHost<SqliteGuardStore,
PaperBalance, PaperIncome>` → `paper::PaperExchange`. No `exec::Rest`, no keys,
no signed endpoint. Virtual balance from `PaperLimits::shadow()`.

Modes: `tetik-shadow` runs until SIGTERM; `tetik-shadow --minutes N` stops
after N minutes and prints one JSON summary. State under `var/shadow/`.

Done when: `cargo build -p tetik-shadow` passes, a `--minutes 2` run against the
real public feed completes, and the summary reports feed klines, wakes, at least
one real model turn and zero signed endpoints.

## S04 — Trade record (#132)

Files: `crates/ledger/src/lib.rs`, `crates/ledger/src/rows.rs` (new),
`crates/ledger/tests/t51_trade_record.rs` (new),
`crates/agent/src/tools/action.rs`, `crates/agent/src/run_loop.rs`,
`crates/agent/tests/t51_episode_lifecycle.rs` (new),
`bins/tetik-core/src/main.rs` (only the episode/mode argument).

Done when: `cargo test -p ledger -p agent` passes; one entry writes one
episode, one order and one fill; a close writes `closed_ms`, `pnl_micro_usd` and
`r_multiple`; replaying the same account events writes no duplicate row.

## S05 — Gate runner (#133)

Files: `deploy/gate.sh` (new), `deploy/systemd/tetik-shadow.service` (new),
`docs/runbook.md`, `justfile`.

Done when: `deploy/gate.sh --shadow --minutes 2` writes `health.jsonl` and
`report.md` under `var/gate/<run>/` and ends with `gate: PASS`; a stale
heartbeat ends in `gate: FAIL` and names the staleness.

## S06 — PR #135 halt/resume/restart

Files: the PR's own files only: `.github/workflows/ci.yml`,
`bins/tetik-core/src/console_bridge.rs`, `bins/tetik-core/src/main.rs`,
`crates/agent/src/run_loop.rs`, `crates/agent/src/tools/action.rs`,
`crates/console/**`, `crates/console/tests/t33_console.rs`, `deploy/disk-guard.sh`,
`deploy/guarded-run.sh`, `i18n/tr.toml`, `justfile`.

Done when: CI's "Development gates" job is green, and the halt tests prove: halt
stops a new entry inside an in-flight model turn, pending entries are cancelled,
resume does not clear a latched guard, and restart restores the durable brake.

## Conflict rule

S04 and S06 both list `crates/agent/src/run_loop.rs` and
`crates/agent/src/tools/action.rs`. S06 owns the PR #135 hunks in those files
first; S04 rebases on top and keeps both sides. If the diff overlaps, the worker
stops and messages the coordinator instead of guessing.

## SHADOW-CI-001 — Repair console bridge test lint failures

Scope: resolve the four `clippy::expect_used` errors reported by CI without
weakening lint settings or changing runtime behaviour. Files:
`bins/tetik-core/src/console_bridge.rs` (test module only).

Done when the bridge tests still assert owner-halt delivery and the resume
latch, and `just check` and `just test` pass. The fix is in the base branch as
636fa34; S06 owns the remaining CI verification.

## SHADOW-CI-002 — Review disk reserve discrepancy

Scope: review CI's 5 GiB override against the VPS 8 GiB minimum and document the
difference between an ephemeral runner and the VPS. Files:
`.github/workflows/ci.yml`, `deploy/disk-guard.sh`, `deploy/guarded-run.sh`.

Done when the runner and VPS policies are written down and verified, and no
persistent data is deleted as part of the check.

## SHADOW-HARDEN-001 — Fail closed when the operator state snapshot cannot be written

**Scope:** A failed periodic `state.json` write must synchronously latch the existing shadow halt path rather than only log and continue. This is not a repair for SIGXFSZ or an assertion that the ledger is durable.

**Allowed files:** `bins/tetik-shadow/src/main.rs` (status publisher and its test module only).

**Done when:** A focused unit test proves a failed publication invokes the halt latch, while a successful publication leaves it clear; `just check`, `just test`, and the signed-boundary check pass on the PR head. Record CI evidence, do not claim acceptance until verified.

## SHADOW-HARDEN-002 — Propagate final ledger flush failure

**Scope:** The shadow shutdown path must not discard a failed ledger flush and then emit a successful run summary. Fail the process result on a flush error, without changing the owner-controlled guard or signed execution surface.

**Allowed files:** `bins/tetik-shadow/src/main.rs` (shutdown path only).

**Done when:** `ledger.flush().await` propagates a contextual error; `just check`, `just test`, and the signed-boundary check pass on this PR head. Record CI evidence; do not claim disk-fault injection or VPS verification without running them.

## SHADOW-HARDEN-003 — Propagate deterministic scenario ledger flush failure

**Scope:** The acceptance scenario must not report PASS if its SQLite ledger flush fails. The current scenario path discards the flush result, unlike the production shutdown path fixed in SHADOW-HARDEN-002.

**Allowed files:** `bins/tetik-shadow/src/main.rs` (scenario shutdown path only).

**Done when:** The scenario propagates a contextual ledger flush error before computing or writing PASS; `just check`, `just test`, and the signed-boundary check pass on this PR head. Do not claim fault injection or VPS validation without evidence.


## SHADOW-HARDEN-004 — Catch SIGXFSZ and stop the shadow runner fail-closed

**Scope:** Register the Linux file-size-limit signal before opening the shadow ledger or publishing state. In both the continuous runtime and deterministic scenario runner, a received SIGXFSZ must latch the existing guard, stop the agent, attempt the existing paper-state/ledger durability path, and exit nonzero without emitting a success summary. This does not claim that a disk-full ledger can always flush or that a final summary can be written.

**Allowed files:**
- `bins/tetik-shadow/src/main.rs` (signal registration, runtime/scenario shutdown branches and focused tests)
- `docs/TASKS.md` (this card only)

**Done when:**
- A Linux process-level regression sends SIGXFSZ to the test process, observes it through Tokio, and proves the bound owner halt hook is invoked.
- Both runtime and scenario paths use the same listener and do not emit a PASS/success summary after the signal.
- PR-head `just check`, `just test`, and `scripts/check-shadow-boundary.sh` pass. Record the exact CI run; do not claim an RLIMIT_FSIZE disk drill or VPS validation unless separately run.


## SHADOW-HARDEN-005 — Never delete prior scenario evidence

**Scope:** Deterministic scenario runs must not remove or reuse artifacts from a
previous run. Each invocation creates a unique evidence subdirectory; a
run-directory collision fails closed. Existing SQLite ledgers, WAL/SHM files,
paper state and guard state are preserved byte-for-byte.

**Allowed files:**
- `bins/tetik-shadow/src/main.rs` (scenario directory allocation and focused test only)
- `docs/TASKS.md` (this card only)

**Done when:**
- A focused test creates a prior ledger sentinel, allocates a later run
  directory, and proves the sentinel is unchanged.
- Reusing the same run id fails without modifying prior artifacts.
- The scenario path contains no cleanup of prior ledger/state files.
- PR-head `just check`, `just test`, and
  `scripts/check-shadow-boundary.sh` pass. Record exact CI evidence.

## SHADOW-HARDEN-006 — Fail closed when paper-state persistence fails

**Scope:** A failed paper snapshot after a closed candle/fill or funding update
must not be logged and ignored. Latch the existing owner brake synchronously,
run the idempotent halt sweep, stop the market-to-agent wake pump, and make the
supervisor exit nonzero without publishing a successful run summary. Shutdown
may retry persistence once, but a successful retry does not erase the original
failure.

**Allowed files:**
- `bins/tetik-shadow/src/main.rs` (run supervisor, market pump snapshot call
  sites, shared failure helper and focused tests only)
- `docs/TASKS.md` (this card only)

**Done when:**
- A focused failure-injection test proves a failed snapshot marks the run
  failed and invokes the synchronous owner halt hook; a successful write leaves
  the brake clear.
- Both candle and funding snapshot paths use the same fail-closed helper and
  stop the pump after failure.
- The supervisor attempts shutdown persistence/ledger flush, then returns an
  error before writing a success summary, even if the retry succeeds.
- PR-head `just check`, `just test`, and
  `scripts/check-shadow-boundary.sh` pass. Record exact CI evidence; do not
  claim an RLIMIT_FSIZE drill or VPS validation unless separately run.



## SHADOW-HARDEN-007 — Fail closed when the market wake source stops early

**Scope:** A public-feed error or a wake channel that closes before the run's
deadline must latch the owner brake, sweep resting entries, persist what exists,
and make the supervisor exit nonzero. A run that measured less than it was asked
to must not publish a successful summary. This does not add feed retry policy:
the stream already reconnects, and this path only covers a terminal error.

**Allowed files:**
- `bins/tetik-shadow/src/main.rs` (feed task, supervisor shutdown branch and focused test)
- `docs/shadow/acceptance.md` (this row only)
- `docs/TASKS.md` (this card only)

**Done when:**
- A focused test proves a run that stops before its deadline is detected, and an
  open-ended run is not.
- The feed task sets its failure flag and calls the existing halt hook on a
  terminal error.
- The supervisor returns an error before writing `summary.json`.
- PR-head `just check`, `just test`, and `scripts/check-shadow-boundary.sh` pass.

## SHADOW-BOUNDARY-001 — Make the no-signed shadow build check a required CI gate

**Scope:** `scripts/check-shadow-boundary.sh` proves the resolved Cargo feature set
for `tetik-shadow`, but the current workflow only runs `just check` and
`just test`. A green workflow therefore does not yet prove that the paper
binary excludes `exec/signed`. Integrate the existing check without changing
crate feature defaults, guard behavior, or the owner-controlled envelope.

**Allowed files:**
- `.github/workflows/ci.yml` (install jq explicitly and run the boundary check
  under the 5 GiB disposable-runner reserve)
- `docs/TASKS.md` (this card only)

**Done when:**
- CI installs jq as an explicit dependency.
- `scripts/check-shadow-boundary.sh` runs through
  `deploy/guarded-run.sh` with `TETIK_MIN_FREE_GIB=5`, after `just check`
  and before workspace tests.
- A PR-head Actions run passes the boundary step and the existing development
  gates; record the exact run in the PR description.
- The script reports `tetik-shadow builds without exec/signed`; a missing
  `exec` artifact or an enabled `signed` feature fails closed.

## SHADOW-HALT-003 — Prioritize queued owner halt over queued market wake

**Scope:** Add a deterministic regression test for the console bridge's biased owner-event selection when both the market and owner queues already contain events. No runtime or guard changes.

**Allowed files:**
- `bins/tetik-core/src/console_bridge.rs` (test module only)

**Done when:** The first forwarded event is owner Halt despite a previously queued market Poll; existing bridge tests and GitHub Actions pass. Record CI evidence in PR #135.

## SHADOW-HALT-004 — Recover owner halt after broadcast lag

**Scope:** Add a deterministic bridge regression for a lagged owner broadcast receiver while the durable control state is halted. Do not change runtime logic or guard/envelope.

**Allowed files:**
- `bins/tetik-core/src/console_bridge.rs` (test module only)

**Done when:** The first forwarded event after lag is an owner Halt with the recovery reason, before a queued market Poll; `just check` and `just test` pass in CI. Record the exact CI run and status in PR #135.

## SHADOW-HALT-005 — Preserve owner halt priority across successive queued market wakes

**Scope:** Add one deterministic test proving that an owner Halt queued before the bridge starts is delivered ahead of multiple already queued market Poll events. Test-only change; do not modify runtime, guard or envelope.

**Allowed files:**
- `bins/tetik-core/src/console_bridge.rs` (test module only)

**Done when:** Halt is first, both Poll events are delivered subsequently, and the PR-head GitHub Actions check/test jobs pass. Record CI evidence in PR #135.

## SHADOW-HALT-006 — Do not synthesize halt on owner-bus lag without a durable latch

**Scope:** Add a deterministic negative regression test for the console bridge when the owner broadcast receiver lags but the durable control state is not halted. Do not change runtime logic, guard, or envelope.

**Allowed files:**
- `bins/tetik-core/src/console_bridge.rs` (test module only)

**Done when:** With a lagged one-event owner bus and a queued market Poll, no synthetic owner Halt is emitted, the Poll is forwarded, and the control remains unhalted. Run `just check` and `just test` in CI and record actual PR-head results; do not claim local/VPS validation.


## SHADOW-HALT-007 — Owner steering ordering

**Scope:** Test queued Halt then Chat ahead of queued Poll.

**Allowed files:** `bins/tetik-core/src/console_bridge.rs` (test module only).

**Done when:** Owner events precede Poll and PR-head CI check/test pass.

## SHADOW-HALT-008 — Queued resume cannot overtake a latched halt

**Scope:** Add one deterministic test for a queued Resume followed by Halt while a market Poll is already queued. Verify the bridge ignores Resume, forwards Halt before Poll, and preserves the durable halt latch. Test-only; no production, guard, envelope or deployment edits.

**Allowed files:**
- `bins/tetik-core/src/console_bridge.rs` (test module only)

**Done when:** PR-head GitHub Actions check/test pass and the exact run is recorded in PR #135. No local or VPS verification may be claimed without evidence.

## SHADOW-HALT-009 — Preserve owner chat after lagged halt recovery

**Scope:** Add one deterministic bridge regression where a one-event owner broadcast queue loses Halt to a subsequent Chat while the durable halt latch remains set. Verify recovery emits Halt, then the retained Chat, before a queued market Poll. Test-only; do not change production runtime, guard, envelope or deployment.

**Allowed files:**
- `bins/tetik-core/src/console_bridge.rs` (test module only)

**Done when:** PR-head CI check/test jobs pass and the exact run is recorded in PR #135. No local/VPS verification claims without measurements.


## SHADOW-HARDEN-008 — Sync every model reply before releasing tool calls

**Scope:** The shadow decision journal must contain every successful provider
reply, including tool-only replies. Append and sync the record before returning
the reply to the agent. If opening, writing or syncing the journal fails, return
an LLM error so the reply's tool calls are never dispatched. Keep the console's
last-decision field text-only; an empty tool-only reply must not erase it.

**Allowed files:**
- `bins/tetik-shadow/src/main.rs` (decision writer, `CountingLlm`, focused tests)
- `docs/TASKS.md` (this card only)

**Done when:**
- A tool-only reply is appended as one JSONL record with its tool names.
- A missing/unwritable journal path surfaces as `llm::LlmError::Transport`.
- `CountingLlm` does not return the reply or its tool calls until `sync_data`
  succeeds, and does not publish an empty `last_decision`.
- PR-head `just check`, `just test`, and the signed-boundary CI step pass.
  No RLIMIT_FSIZE or VPS drill may be claimed from these unit tests.

## COND-127A — Measure the condition from episodes and sleep

**Scope:** Persist each `sleep` call as a `sessions` row, read closed episode
outcomes and the last-24h sleep window, and print the measured condition on the
state card. The guard does not deny on the bucket yet, so the text carries
`(not enforced)`. No change to `config/envelope.toml`, `crates/guard` denial
paths, or the signed surface.

**Allowed files:**
- `crates/ledger/src/lib.rs` (session write, episode/sleep readers)
- `crates/guard/src/lib.rs` and `crates/guard/src/condition.rs` (`Option` inputs)
- `crates/guard/tests/t20_condition.rs`
- `crates/agent/src/condition.rs` (new)
- `crates/agent/src/lib.rs`, `crates/agent/src/run_loop.rs`
- `crates/agent/src/tools/action.rs` (trait and host sleep take)
- `crates/agent/tests/t127_condition_inputs.rs` (new)
- `docs/TASKS.md` (this card only)

**Done when:**
- Unknown sleep is `Bad` with `sleep_not_measured`; unknown scorecard is a named
  reason and never a made-up penalty.
- Only sleep that overlaps the last 24h counts; no row means `None`, not zero.
- Three closed losses produce `consecutive_losses = 3` and `losing_streak`; a
  win ends the streak.
- The state card prints `good`/`medium`/`bad` with reason codes and
  `(not enforced)`; it never prints `good` for an unmeasured input.
- `just check` and the agent/guard/ledger tests pass.

## COND-127B — Enforce the condition and tilt on new entries

**Scope:** The guard's entry path applies the measured condition and the tilt
cooldown to new risk only. `good` trades at full size, `medium` trades at half
the requested lots floored to whole lots, `bad` and any unreadable input deny,
and an active cooldown denies. Exits (`close`, `reduce`, reduce-only orders),
protective stops and targets, and cancels are never gated, so the owner can
always flatten or protect. The check runs immediately before the exchange call,
not when the model first sees the account. No change to `config/envelope.toml`,
the guard's own denial paths, or the signed surface.

**Allowed files:**
- `crates/agent/src/tools/action.rs` (entry gate, attachment point, new-risk predicate)
- `crates/agent/src/condition.rs` (tilt read from the same episode rows)
- `crates/agent/src/run_loop.rs` (drop the `(not enforced)` suffix)
- `bins/tetik-core/src/main.rs`, `bins/tetik-shadow/src/main.rs` (attach the record)
- `crates/agent/tests/t127b_enforcement.rs` (new)
- `docs/TASKS.md` (this card only)

**Done when:**
- Three consecutive losses deny a new entry with `condition_bad` /
  `losing_streak`, and a cancel still goes through.
- `medium` halves the quantity and floors it: 5 requested lots place 2;
  1 requested lot denies with `condition_medium_qty_too_small`. It never rounds
  up to reach the limit.
- An active tilt cooldown denies with `tilt_cooldown`; once it has expired the
  entry is allowed. The streak and the cooldown survive a ledger reopen.
- A missing sleep row denies with `condition_bad` / `sleep_not_measured`.
- A protective stop on an open position is allowed while the condition is bad.
- `just check`, `cargo clippy --workspace --all-targets -- -D warnings`, and the
  guard/ledger/agent tests pass.

**Evidence (2026-11-16, branch `t127b-enforce`):**

```
$ cargo test -p agent --test t127b_enforcement
running 5 tests
test a_protective_stop_is_not_condition_gated ... ok
test medium_halves_the_quantity_and_floors ... ok
test three_losses_deny_a_new_entry_but_not_a_cancel ... ok
test losses_survive_a_restart_and_unknown_sleep_is_bad ... ok
test a_tilt_cooldown_denies_an_entry_and_expires ... ok

test result: ok. 5 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.13s

$ cargo fmt --all --check && cargo clippy --workspace --all-targets -- -D warnings
FMT_OK
CLIPPY:0

$ cargo test -p guard -p ledger -p agent
test result: ok.  (all suites green, 0 failed)
```

## COND-127C — Prove the condition gate through the order path

**Scope:** The 127b acceptance checks the verdict in isolation. This card drives
three stop-outs through the real tool path — `preflight`, `place_order`, the
guard, the sim exchange, the fill poll that closes each episode — and shows the
next entry is refused while management stays open. No product behaviour changes:
the test found that the two-stop cooldown fires before the three-loss streak
does, so the streak path is tested with the cooldown out of the way. Revenge-zone
labelling and the fills fallback for the streak are left for COND-127D.

**Allowed files:**
- `crates/agent/tests/t127c_three_stops.rs` (new)
- `docs/TASKS.md` (this card only)

**Done when:**
- Two stop-outs through the order path make the third entry fail with
  `guard_denied` / `tilt_cooldown`, after `preflight` passed.
- With the cooldown removed, three stop-outs make the fourth entry fail with
  `guard_denied` / `condition_bad` and `losing_streak` in the reason, after
  `preflight` passed.
- While that entry is refused, cancelling a resting order still goes through.
- `cargo clippy -p agent --all-targets -- -D warnings` and the tests pass.

**Evidence (2026-11-16, branch `t127c-inputs`):**

```
$ cargo test -p agent --test t127c_three_stops
running 2 tests
test two_stop_outs_start_a_cooldown_that_denies_the_next_entry ... ok
test three_stop_outs_deny_the_next_entry_and_an_exit_still_goes_through ... ok

test result: ok. 2 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.07s

$ cargo fmt --all --check && cargo clippy -p agent --all-targets -- -D warnings
CLIPPY:0
```

## SHADOW-GATE-001 — Name an unwritable var/gate in preflight

**Scope:** `deploy/gate.sh` creates the run directory before the numbered
preflight, so an unwritable `var/gate` aborted with a raw `mkdir` error instead
of the one-line named check the script promises. Check the gate root before
creating the run directory; do not change sampling, verdict rules, or any
systemd unit.

**Allowed files:**
- `deploy/gate.sh` (preflight only)
- `docs/TASKS.md` (this card only)

**Done when:**
- `chmod 0555 var/gate` makes the gate exit non-zero with
  `gate: FAIL var: ... is not writable` before starting a process.
- `--help` exits zero; `--fail-fast-on-stale-heartbeat` still goes red on a
  heartbeat that is never refreshed.
- `bash -n deploy/gate.sh` passes. No change to `config/`, `crates/` or any
  ledger.


## SHADOW-GATE-002 — Require proof that the shadow runtime completed its requested duration

**Scope:** After SHADOW-GATE-001 made unwritable preflight failures explicit,
the gate still treated any shadow child exit as an expected clean completion
and stopped sampling at its own deadline. The real runtime starts its own
`--minutes` clock after initialization, so the gate can send SIGTERM before
that deadline. Require a successful child exit and a summary with
`interrupted:false` and the exact requested `minutes`; wait a bounded grace
period for the runtime to finish naturally. A process first observed dead
after the deadline is not proof that it survived to the deadline: require a
live sample at/after the deadline, or (for the real binary only) its exact
runtime completion summary. The fallback harness has no summary proof and
must fail closed when the polling boundary is ambiguous. Early exits,
interrupted runs, missing/malformed summaries and duration mismatches fail.

**Allowed files:**
- `deploy/gate.sh` (shadow completion wait, exit status and report only)
- `deploy/gate-state.sh` (pure completion predicates)
- `deploy/gate-state-test.sh` (predicate regression tests)
- `.github/workflows/ci.yml` (run the shell regression test)
- `docs/runbook.md` (gate lifecycle and stale-heartbeat wording)
- `docs/shadow/acceptance.md` (D15 row only)
- `docs/TASKS.md` (this card only)

**Done when:**
- A shadow child that exits before the requested deadline is red.
- The gate waits up to 120 seconds beyond its sampling deadline for the real
  runtime's own deadline and natural exit; it does not terminate a healthy run
  merely because startup consumed time.
- A real runtime summary is accepted only with `interrupted:false` and
  `minutes` equal to the requested duration; nonzero child exit or missing,
  malformed, interrupted or mismatched summary fails.
- `bash deploy/gate-state-test.sh` covers deadline boundaries, zero/nonzero
  child exits, invalid exit evidence, the late-observation/no-live-sample race,
  and all summary completion states.
- A live sample at/after the requested deadline proves survival; a late
  observation without that sample is `unproven`. Only the real binary's exact
  completion summary may resolve that ambiguity; the fallback cannot.
- PR-head CI passes. The real
  `deploy/gate.sh --shadow --minutes 2` run and stale-heartbeat drill remain
  acceptance evidence; the earlier #133 closure covers its original T52 checks,
  not this completion-proof regression.

**Evidence (2026-11-16, local drills on the PR head merged with `main`):**

- Stale heartbeat: a runner that never writes `var/shadow/state.json` is red at
  the first sample, `heartbeat missing (never refreshed)`, exit 1.
- Early clean exit: a runner that exits 0 five seconds into a one-minute run is
  red at sample 7, `shadow process exited before the requested deadline`, exit 1.
- Duration mismatch: a runner that exits 0 after the gate's own deadline with a
  summary claiming `minutes: 5` for a one-minute run is red,
  `shadow summary does not prove the requested duration (completion=duration_mismatch)`,
  exit 1. The gate kept sampling past its deadline instead of killing the child,
  which is the completed-run path this card adds.
- Crash before the deadline: a crash is now reported as
  `shadow process exited with status 1`, not as an early exit. Found while
  running the real binary without its model key; the predicate test covers it.
- The real two-minute `tetik-shadow` run could not be completed here: the
  runtime needs `OPENCODE_GO_API_KEY` and `KASA_TOKEN`, and this machine has
  neither. The gate correctly went red on that crash, and the usage text no
  longer claims shadow mode is keyless. D15 stays open until a green
  two-minute run is recorded with the real key.

## SHADOW-GATE-003 — Reject malformed and future heartbeat timestamps

**Scope:** The gate currently subtracts an unvalidated JSON `updated_ms` or file
mtime from the current time. A malformed value can abort the sampler without a
named gate verdict, while a future timestamp produces a negative age and can
look fresh indefinitely. Validate both preflight and sampled heartbeat times
through one pure, bounded integer predicate. Preserve the existing distinction
between a missing heartbeat (allowed during ordinary shadow startup, red in
fail-fast mode) and a malformed heartbeat (always red).

**Allowed files:**
- `deploy/gate.sh` (heartbeat preflight and sampling only)
- `deploy/gate-state.sh` (pure timestamp-age predicate)
- `deploy/gate-state-test.sh` (predicate regression tests)
- `docs/TASKS.md` (this card only)

**Done when:**
- An older or equal integer timestamp returns its exact non-negative age.
- A future timestamp has a distinct nonzero result; malformed, fractional,
  negative, or overlong values fail closed without arithmetic evaluation.
- Both JSON `updated_ms` and filesystem mtime paths use the same predicate
  during preflight and sampling.
- A malformed/future heartbeat produces a named red reason; a missing heartbeat
  retains the existing fail-fast/startup semantics.
- `bash -n deploy/gate.sh deploy/gate-state.sh deploy/gate-state-test.sh` and
  `bash deploy/gate-state-test.sh` pass in PR-head CI.
- D15 remains open until the real two-minute shadow runtime and stale-heartbeat
  end-to-end drills are recorded. Do not claim VPS verification without access.
## V01 — Market archiver for the USDⓈ-M universe

**Scope:** The first real Tetik 2.0 component. Collect, every five minutes, the
listed universe (~150 liquid USDT-margined perpetuals) and, per symbol, the mark
price, funding rate, open interest and taker buy/sell volume. Cells are aligned
to 5-minute UTC boundaries and keyed by their own source cell, so a restart
cannot duplicate a row. Every datum that could not be collected is written as a
named `missing` row; nothing is silently zero. A `report` command turns the
stored rows into a 24-hour completeness report. One process, one SQLite file,
no broker, no scheduler, no new framework: the collector reuses `core::Clock`,
`core::retry`, `Price` ticks and the ledger's SQLite pragmas.

Selection is deterministic: USDT quote, `PERPETUAL`, `TRADING`, ranked by 24h
quote volume, top `max_symbols`. Public endpoints only (`exchangeInfo`,
`ticker/24hr`, `premiumIndex`, `futures/data/openInterestHist`,
`futures/data/takerlongshortRatio`), no keys, no signed surface.

**Allowed files:**
- `crates/archive/` (new crate: cell math, store, source, collector, report)
- `bins/tetik-archive/` (new binary: `collect`, `report`)
- `config/archive.toml` (new; thresholds only, not `envelope.toml`)
- `docs/TASKS.md` (this card only)

**Done when:**
- Restarting mid-run never duplicates a row: every table has a natural primary
  key on `(symbol, cell_ms)` and inserts are idempotent; a test re-runs the same
  cycle twice and counts rows.
- Every datum that could not be collected is marked: a failed fetch writes a
  `missing(dataset, symbol, cell_ms, reason, attempts)` row, a later successful
  fetch deletes that row, and the report prints both attempted-and-failed and
  never-attempted cells as gaps.
- A 24-hour report prints, per dataset, expected cells, present cells, missing
  cells with reasons, the worst symbols and the longest gap run.
- Memory is bounded: the collector holds one universe list and one cycle of
  rows, and no per-cell history.
- The disk budget is enforced before a cycle, not after the disk fills.
- The request budget never exceeds the configured share of the exchange's own
  `REQUEST_WEIGHT` limit; a 429 honours `Retry-After` and is recorded.
- `cargo fmt --all --check`, `cargo clippy -p archive -p tetik-archive
  --all-targets -- -D warnings`, `cargo test -p archive` pass.

**Evidence (2026-11-16, branch `v01-archiver`, real public endpoint):**

```
$ cargo test -p archive
test result: ok. 27 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out

$ tetik-archive collect --once
archive: https://fapi.binance.com cell_ms=300000 max_symbols=150 max_disk_mib=512 db=var/archive/market.sqlite
archive: cell=1794859500000 outcome=ok symbols=150 written=900 missing=0 requests=303

$ sqlite3 var/archive/market.sqlite "select count(*) from marks; ... from open_interest; ... taker_flow; ... universe; ... cycles; ... missing;"
150|300|300|150|1|0

$ tetik-archive report --hours 1
market archive 1794856325728 .. 1794859500000 (12 cells of 300000 ms, 150 symbols)
cycles recorded 1/12
universe       expected         12  present          1  missing        0  never_attempted       11  coverage 8%
marks          expected       1800  present        150  missing        0  never_attempted     1650  coverage 8%
open_interest  expected       1800  present        251  missing        0  never_attempted     1549  coverage 13%
taker_flow     expected       1800  present        300  missing        0  never_attempted     1500  coverage 16%
```

Replaying the same cell leaves `marks=150`, `universe=150`, `cycles=1`
unchanged; new rows only appear for new source cells. The unit test
`a_restart_does_not_duplicate_a_row` reopens the file and replays one cycle.

Two real-endpoint defects were found and fixed by the smoke run: 24h quote
volume and open-interest notional carry eight decimals, so a 1e-6 scale
rejected 115 symbols; both are now stored at 1e8 without rounding. The cycle
cell is the last completed cell, so the report window can cover it.

Dependency direction (the CI gate that rejected the first head, because the new
crate was not yet declared):

```
$ cargo run -p xtask -- deps
dependency graph OK (20 crates)
```

`cargo fmt --all --check`: clean.
`cargo clippy -p archive -p tetik-archive --all-targets -- -D warnings`: clean.
`cargo test -p archive -p tetik-archive --all-features`: `27 passed; 0 failed`.
## V01U — Archive deployment unit and runbook

**Scope:** Install the V01 archiver the way every other Tetik process is
installed: one systemd unit under `/opt/tetik`, no `EnvironmentFile`, no
exchange key. The unit must not be able to sign an order, and it must yield CPU
and I/O to the trading core. The runbook gains the install command, the
completeness report and the two stop conditions (disk budget, exchange ban).

**Allowed files:**
- `deploy/systemd/tetik-archive.service` (new)
- `docs/runbook.md` (archive section and the host layout table)
- `docs/TASKS.md` (this card only)

**Done when:**
- `systemd-analyze verify deploy/systemd/tetik-archive.service` reports only
  that `/opt/tetik/bin/tetik-archive` is not installed on the verifying host;
  no syntax, key or ordering error.
- The unit's paths match the runbook host layout: `WorkingDirectory=/opt/tetik`,
  `ExecStart=/opt/tetik/bin/tetik-archive collect`, `ReadWritePaths=/opt/tetik/var`.
- The unit reads no `EnvironmentFile` and has no `BINANCE_API_KEY` or
  `BINANCE_API_SECRET` in scope.
- The runbook install block installs and enables the unit with the others, and
  the archive section states the database path, the report command and what exit
  codes 2 and 3 mean.
- `cargo fmt --all --check` and `just check` still pass (nothing in `crates/`
  changes).

## V02 — Historical kline and funding dataset with a point-in-time universe

**Scope:** Tetik 2.0 roadmap step 2. Ingest public Binance USD-M `data.binance.vision`
monthly kline and funding archives into one SQLite file, for every symbol that
ever traded (delisted symbols included), so an event study can ask "what was in
the universe on this date" without look-ahead. No exchange key, no signed
surface, no order path.

Prices, volumes and notionals are stored as exact integers scaled by `1e8`
(`core::Price` is BTCUSDT-only and would silently zero an altcoin). Funding
rates are parts per billion, like the V01 archive. A month is ingested in one
transaction and recorded in `months`; a rerun skips it, and `INSERT OR IGNORE`
makes an interrupted rerun safe. The `.CHECKSUM` beside every archive is
verified before a byte is parsed, and a failed symbol-month becomes a row in
`failures` with its reason instead of a silent hole.

**Allowed files:**
- `crates/dataset/` (new crate: fixed, month, listing, config, source, csv, store, report, sync)
- `bins/tetik-dataset/` (new binary: `sync`, `report`)
- `config/dataset.toml` (new; thresholds only, not `envelope.toml`)
- `Cargo.toml` (workspace member dependency and the `zip` dependency)
- `xtask/src/deps.rs`, `xtask/tests/cli.rs` (declare the new library)
- `docs/TASKS.md` (this card only)

**Done when:**
- `tetik-dataset sync --dry-run` lists the symbol-months it would fetch without
  downloading a byte, and the plan is deterministic for the same bucket.
- A rerun of the same month makes no duplicate candle or funding row, and a
  month recorded in `months` is not downloaded again.
- A checksum mismatch and a malformed CSV line each become a named `failures`
  row; the run continues to the next symbol-month.
- `tetik-dataset report` prints, per month, expected symbols (point-in-time
  universe), present symbols, missing symbols with count, rows and failures.
- The disk budget is checked before each download; exceeding it stops the run
  with exit code 2 and deletes nothing.
- The uncompressed archive size is bounded before parsing (zip-bomb guard).
- `cargo fmt --all --check`, `cargo clippy -p dataset -p tetik-dataset
  --all-targets -- -D warnings`, and `cargo test -p dataset` pass.

**Evidence (2026-11-16, branch `v02-dataset`):**

```
$ cargo test -p dataset
test result: ok. 35 passed; 0 failed; 0 ignored

$ cargo clippy -p dataset -p tetik-dataset --all-targets -- -D warnings
CLIPPY:0
$ cargo deny check
advisories ok, bans ok, licenses ok, sources ok
$ cargo fmt --all --check
FMT_OK

$ tetik-dataset sync --symbols BTCUSDT --from 2025-01 --to 2025-01 --no-funding --dry-run
plan: klines BTCUSDT 2025-01
sync: dry-run planned=1 skipped=0 deferred=0
(the same command twice printed byte-identical output)

$ tetik-dataset sync --symbols BTCUSDT --from 2025-01 --to 2025-01 --no-funding
fetched: klines BTCUSDT 2025-01 rows=8928 bytes=412755
sync: planned=1 skipped=0 fetched=1 failed=0 deferred=0 rows=8928 bytes=412755

$ tetik-dataset report --from 2025-01 --to 2025-01
klines 5m: 1 month(s), 2025-01..=2025-01
2025-01  expected    1  present    1  rows      8928  failures   0

$ tetik-dataset sync --symbols BTCUSDT --from 2025-01 --to 2025-01 --no-funding
sync: planned=0 skipped=1 fetched=0 failed=0 deferred=0 rows=0 bytes=0
```

Stored values are exact: `93548.80` -> `open_e8=9354880000000`,
`341.604` -> `volume_e8=34160400000`, 8176 trades, matching the CSV row.

The funding smoke run caught a real defect: Binance writes small rates in
scientific notation (`5.5E-7`), which the plain decimal parser rejected. The
parser now scales the mantissa and exponent in integers and still refuses a
value that needs more precision than the scale. After the fix:

```
$ tetik-dataset sync --symbols BTCUSDT --from 2025-02 --to 2025-02
fetched: funding BTCUSDT 2025-02 rows=84 bytes=854
sync: planned=1 skipped=1 fetched=1 failed=0 deferred=0 rows=84 bytes=854
$ tetik-dataset report --dataset funding --from 2025-02 --to 2025-02
2025-02  expected    1  present    1  rows        84  failures   0
```

The failed attempt had left a `failures` row; the successful ingest cleared it,
and `SELECT count(*) FROM failures` is now 0.

## V03 — Daily aggregation, event labels and the base rate

**Scope:** Tetik 2.0 roadmap step 3, first slice. Turn the V02 candles into UTC
days, label the days a +20% / +40% move occurred, and print the base rate those
signals must beat. No signal is evaluated yet: this card only defines the
denominator honestly, so "the signal fired and nothing happened" is countable
in the next card.

A day is a UTC calendar day built from the interval's candles. It is
`complete` only when it holds every expected candle, so a truncated first or
last day cannot masquerade as a quiet one. The label reference is the previous
day's close (close-to-close return) and the day's high against that close (the
tradable excursion); both are integer parts per billion, floor-divided so
19.9999% never rounds up to the 20% threshold. Thresholds come from
`config/dataset.toml`, never from code.

**Allowed files:**
- `crates/dataset/src/study.rs` (new: aggregation, labels, base rate)
- `crates/dataset/src/lib.rs`, `crates/dataset/src/store.rs` (exports and a
  crate-internal connection accessor)
- `crates/dataset/src/config.rs`, `config/dataset.toml` (`[label]` thresholds)
- `bins/tetik-dataset/src/main.rs` (`aggregate`, `label`, `baserate`)
- `docs/TASKS.md` (this card only)

**Done when:**
- `tetik-dataset aggregate` writes one `days` row per symbol and UTC day with
  the day's open, high, low, close, quote volume and candle count, idempotent
  on rerun; a day with fewer than the expected candles is marked incomplete.
- `tetik-dataset label` writes one `labels` row per complete day with the
  previous close as reference: `ret_ppb`, `excursion_ppb`, `up20`, `up40`.
- `tetik-dataset baserate` prints total days, up20 and up40 counts, the base
  rate in parts per million, and the same per month; `--json` prints the same
  numbers machine-readably.
- The first day of a symbol has no label (no previous close), and an
  incomplete day is labelled but counted in the report as incomplete.
- Tests cover a two-day fixture, a partial day, an exact threshold case and an
  existing-close reference; `cargo test -p dataset`, clippy with
  `-D warnings` and `cargo fmt --all --check` pass.

**Evidence (2026-11-16, branch `v03-study`):**

```
$ cargo test -p dataset
test result: ok. 40 passed; 0 failed; 0 ignored

$ cargo clippy -p dataset -p tetik-dataset --all-targets -- -D warnings
CLIPPY:0
$ cargo fmt --all --check
FMT_OK
```

On the real BTCUSDT 5m months ingested by V02 (`var/dataset/market.sqlite`):

```
$ tetik-dataset aggregate
aggregate: interval=5m days=59

$ tetik-dataset label
label: interval=5m labels=58 up_bp=2000 big_bp=4000

$ tetik-dataset baserate
baserate 5m: days=58 complete=58 up20=0 (0 ppm) up40=0 (0 ppm)
2025-01  days=    30 complete=    30 up20=    0 (0 ppm) up40=    0 (0 ppm)
2025-02  days=    28 complete=    28 up20=    0 (0 ppm) up40=    0 (0 ppm)
```

Cross-check against the raw archive: 2025-01-01 aggregates to
`open=9354880000000, high=9516120000000, low=9279650000000,
close=9458090000000, candles=288, complete=1`, and the last candle before
2025-01-02 closes at `9458090000000`. The 2025-01-02 label uses that number as
`ref_close_e8`, stores `close_e8=9696750000000`, `ret_ppb=25233424`
(+2.5233424%) and `excursion_ppb=34272247` (+3.4272247%), both below +20%.
`--json` prints the same counts. BTC had no +20% day in this window, which is
the expected base rate, not a defect.

## V04 — Dataset and study operator runbook

**Scope:** V02 and V03 ship tools an operator has to run by hand: the historical
backfill, its coverage report, the daily aggregation, the labels and the base
rate. This card documents them in the runbook and adds the missing `just`
recipe, so the next operator does not read source to start a backfill.

**Allowed files:**
- `docs/runbook.md` (dataset and study section)
- `justfile` (`dataset` recipe)
- `docs/TASKS.md` (this card only)

**Done when:**
- The runbook states the database path, the bucket, the disk budget and the two
  stop conditions; how to run a dry-run, a bounded backfill and how to resume
  (a rerun skips recorded months); and the order `sync -> report ->
  aggregate -> label -> baserate`.
- The runbook names the derived tables and that `baserate` is the denominator a
  signal must beat.
- `just --dry-run dataset sync --dry-run` prints the forwarded command, and
  `just dataset --help` reaches the CLI.
- `just check` still passes.

## SHADOW-CONSOLE-001 — Reject future shadow snapshot timestamps

**Scope:** The owner console currently clamps a future `updated_ms` to age zero,
which can make a clock-skewed or malformed shadow snapshot appear fresh. Reject
future timestamps instead of treating them as current. Keep the caller-supplied
clock, the existing missing-timestamp behavior, and the read-only snapshot
contract unchanged.

**Allowed files:**
- `crates/console/src/shadow.rs` (timestamp validation and focused tests only)
- `docs/TASKS.md` (this card only)

**Done when:**
- A timestamp greater than `now_ms` returns a named error containing both
  values and cannot produce `available:true` / `fresh:true`.
- A timestamp equal to `now_ms` remains valid with age zero.
- A past timestamp retains its exact non-negative age; a missing timestamp
  remains available but not fresh.
- `cargo test -p console shadow::tests` and PR-head CI pass without changing
  guard/envelope, signed execution, deployment, or persistent trading data.
## V02F — Base volume at a scale that cannot overflow

**Scope:** The V02 backfill found a real archive row that the reader rejected:
`1000SATSUSDT-5m-2025-01.zip` line 5557 has base volume `94882042450`, and at
the 1e8 scale that is 9.49e18, past `i64::MAX` (9.22e18). The value is correct:
a low-priced token trades a very large number of base units. The field scale is
wrong, not the row.

Base volume and taker buy base volume move to a 1e4 scale
(`SCALE_QTY`), whose ceiling is roughly 9.2e14 base units; 1e-4 of a token is
far below any quantity the harness can trade. Prices, quote volume and
notionals stay at 1e8, where the ceiling is 9.2e10 USDT for one candle and the
precision matters.

This is a schema change: the columns are renamed `volume_e4` and
`taker_buy_base_e4`, so a database written by V02 must be rebuilt. No data is
migrated silently in place; the dataset file is derived and re-downloading is
the honest path.

**Allowed files:**
- `crates/dataset/src/fixed.rs` (scale constant and parser)
- `crates/dataset/src/csv.rs` (row fields and parsing)
- `crates/dataset/src/store.rs` (schema and insert)
- `crates/dataset/src/study.rs`, `crates/dataset/src/report.rs` (test fixture
  fields only)
- `crates/dataset/src/sync.rs` (test fixture fields only)
- `crates/dataset/src/lib.rs` (exports and the unit-scale sentence)
- `docs/TASKS.md` (this card only)

**Done when:**
- `94882042450` parses without overflow and `parse_scaled_qty` rejects a value
  that would exceed `i64`.
- The 1000SATSUSDT January 2025 month ingests end to end and its first row
  stores `volume_e4 = 948820424500000`.
- `cargo test -p dataset`, clippy with `-D warnings` and `cargo fmt --all
  --check` pass.

**Evidence (2026-11-16, branch `v02f-volume-scale`):**

```
$ cargo test -p dataset
test result: ok. 41 passed; 0 failed

$ cargo clippy -p dataset -p tetik-dataset --all-targets -- -D warnings
CLIPPY:0
$ cargo fmt --all --check
FMT_OK
```

The real archive that failed now ingests end to end:

```
$ tetik-dataset sync --symbols 1000SATSUSDT --from 2025-01 --to 2025-01 --no-funding
fetched: klines 1000SATSUSDT 2025-01 rows=8928 bytes=391044
sync: planned=1 skipped=0 fetched=1 failed=0 deferred=0 rows=8928 bytes=391044
$ tetik-dataset report --from 2025-01 --to 2025-01
2025-01  expected 1  present 1  rows 8928  failures 0

$ sqlite3 .../market.sqlite \
  "select open_ms, volume_e4, taker_buy_base_e4, quote_volume_e8
   from candles where open_ms=1737356100000;"
1737356100000|948820424500000|503425299490000|1121034759620000
```

`948820424500000` is `94882042450 * 1e4`, the raw row exactly. The V02
database must be rebuilt: the column names and scale changed, and a silent
in-place migration would mix two meanings in one column.

## 2.0 lane — discovery and opportunity

The 2.0 layer is additive: it reads the V01/V02 data and the public market, and
writes its own candidate, plan and paper-trade tables. It does not import
`guard`, `ledger` or `exec`, does not sign a request and does not touch
`config/envelope.toml`, `crates/guard` or `tests/safety/`.

### V05 — baseline rule over the V03 tables

Files: `crates/radar/src/replay.rs`, `crates/radar/src/bar.rs`,
`bins/tetik-radar/src/main.rs`, `Cargo.toml`, `xtask/src/deps.rs`.

The baseline is the null model every radar signal must beat: a four-hour
breakout, last-hour volume above 1.5x its prior-day median, and positive
four-hour relative strength against BTC. It is measured on the same window as
the radar, net of 14 bps round-trip cost, against the unconditional four-hour
base rate.

Done when: `target/release/tetik-radar baseline --from 2026-06-15 --to
2026-10-20 --symbols 150` prints base and signal hit rates and mean net
returns, and the result is recorded even when the edge is negative.

Evidence (2026-11-17, frozen snapshot `var/radar/frozen-20261117.sqlite`):

```
in sample 2026-06-15..2026-10-20
samples=111743 signals=1228 base_hit=45.68% signal_hit=41.36%
base_mean=26bps signal_mean=30bps edge=+4bps edge_hit=-4pp

out of sample 2026-01-01..2026-05-31
samples=125067 signals=1240 base_hit=44.93% signal_hit=43.95%
base_mean=9bps signal_mean=-10bps edge=-20bps edge_hit=0pp

out of sample 2025-11-01..2025-12-31
samples=52556 signals=449 base_hit=39.79% signal_hit=38.08%
base_mean=-30bps signal_mean=-37bps edge=-7bps edge_hit=-1pp
```

The baseline mean edge is slightly positive in sample but the hit rate is
lower, and both out-of-sample windows are negative. The 2.0 desk must not
promote a breakout policy on this evidence; the replay book below is the
separate, stricter test.

### V06 — deterministic radar and lifecycle

Files: `crates/radar/src/lib.rs`, `bar.rs`, `dataset.rs`, `features.rs`,
`classification.rs`, `score.rs`, `store.rs`, `live.rs`,
`bins/tetik-radar/src/main.rs`.

The scanner ranks the full USD-M universe with integer features, scores five
axes (probability, direction, entry, executability, trap), classifies movement
kind and phase, and keeps one durable lifecycle row per symbol with TTL,
promotion and dedup. Live discovery uses the public ticker endpoint, then
klines only for the top symbols; the archive supplies funding, open interest
and taker flow when present.

Done when: unit tests cover flat, breakout, trap, TTL and promotion; a
historical `scan` on the real dataset and a public `live --once` both produce
candidates; no signed surface is linked.

Evidence (2026-11-17):

```
$ target/release/tetik-radar live --once --top 40 --json
at_ms=1794872700000 tickers=40 scanned=39 candidates=2
ready: MUUSDT total=75, MUUUSDT total=72

$ target/release/tetik-radar scan --at 2026-10-01 --symbols 30 --top 8
symbols=231 candidates=3 ready=2
```

### V07 — opportunity book and three playbooks

Files: `crates/radar/src/plan.rs`, `crates/radar/src/book.rs`,
`crates/radar/src/replay.rs`, `crates/radar/src/store.rs`,
`bins/tetik-radar/src/main.rs`.

Early move, trend rider and post-pump reversal share one risk-first planner:
structural stop, wider-of ATR minimum, net-of-cost R rejection, limit entry at
the breakout retest or pullback, exact integer size. The book runs one global
risk budget (0.5 percent per trade, at most 3 open, at most 2 per side), a
daily loss halt, a symbol cooldown and halved size after two losses. Generic
shorts are refused unless a funding/OI squeeze is visible.

Done when: a 127-day replay produces trades, the equity curve and drawdown,
and the report separates gross PnL, costs and R against the standard risk unit.
The 1.5 ledger is untouched.

Evidence (2026-11-17, frozen snapshot `var/radar/frozen-20261117.sqlite`):

```
replay 2026-06-15..2026-10-20 symbols=150 scanned=446931
candidates=17708 ready=10125 alerts=1918
book trades=846 wins=341 losses=505 win=40.30% netR=+37.27R
pf=1.10 maxDD=9.47% final=1186.37 USDT skips=1072
```

This is an in-sample, shadow-only result. Funding is absent from the historical
dataset, so the next pass must charge funding before promotion.

Out of sample 1 (2026-01-01..2026-05-31, 150 symbols, one-hour decisions):

```
replay symbols=150 scanned=500212 candidates=16051 ready=9543 alerts=1941
book trades=976 wins=357 losses=619 win=36.57% netR=-27.73R
pf=0.93 maxDD=25.41% final=861.32 USDT skips=965
```

Out of sample 2 (2025-11-01..2025-12-31, 150 symbols, one-hour decisions):

```
replay symbols=150 scanned=210215 candidates=9285 ready=5517 alerts=741
book trades=373 wins=129 losses=244 win=34.58% netR=-17.70R
pf=0.90 maxDD=11.43% final=911.46 USDT skips=368
```

The book does **not** survive either out-of-sample window. The in-sample gain
was overfit to the June-October window. The radar remains an evaluation
framework and a shadow research tool; no playbook is promoted and no capital
is allocated.

### V08 — Chief Trader and Skeptic desk

Files: `crates/radar/src/desk.rs`, `prompts/radar/chief.md`,
`prompts/radar/skeptic.md`, `prompts/schemas/radar_verdict.json`,
`bins/tetik-radar/src/main.rs`.

Ready candidates may be sent to two model calls on the configured
`deepseek-v4.1-flash` role: the Chief argues for the plan, the Skeptic attacks
it, and the deterministic combination records `enter` only when the Chief says
enter and the Skeptic does not veto. Decisions are advisory and stored in
`var/radar/radar.sqlite`; no order path exists.

Done when: `live --desk` or `desk --input` returns one decision per candidate,
names the flash model, and records a non-zero estimated cost in the budget
guard; a missing `OPENCODE_GO_API_KEY` fails closed.

Evidence (2026-11-17):

```
$ target/release/tetik-radar desk --input var/radar/live-latest.json --max 2
MUUSDT  chief=skip  skeptic=veto  final=skip  model=deepseek-v4.1-flash
MUUUSDT chief=enter skeptic=veto final=skip  model=deepseek-v4.1-flash
```

The desk refused both live candidates; the deterministic gate and the Skeptic
agree that a late breakdown is not a paper trade.

### V09 — restart-safe live paper book and production runbook

Files: `crates/radar/src/paper.rs`, `crates/radar/src/live.rs`,
`bins/tetik-radar/src/main.rs`, `deploy/systemd/tetik-radar.service`,
`docs/RADAR.md`.

`live --paper` persists open positions, pending limit entries and realized
equity in `var/radar/paper.sqlite`. It marks positions against closed public
five-minute bars, applies stops, targets and the time stop with gap-aware
fills, and refuses new entries on stale scans, a daily loss halt, the
`TETIK_RADAR_NO_NEW` kill switch or full risk caps.

Done when: a restart reloads open positions and pending orders, equity is
recomputed from closed rows, health is written every cycle, a stale symbol is
skipped rather than marked on old bars, and no signed order surface is linked.

Evidence (2026-11-17):

```
$ target/release/tetik-radar live --once --top 40 --paper --paper-db var/radar/paper-smoke.sqlite
live   at=2026-11-17T08:55Z tickers=40 scanned=39 candidates=1 ready=0
paper  equity=1000.00 USDT day=0.00 USDT open=0 pending=0 opened=0 closed=0 stale=false halt=false

$ cargo test -p radar
test result: ok. 36 passed; 0 failed
```

The smoke cycle found no ready candidate, so it opened no position. The
paper book is production infrastructure, not a profit result: the long-only
breakout still has no validated edge after the frozen-snapshot replay.
