# Tetik2 — Go-native rebuild plan

Status: **phase 0 / foundation**, 2026-11-23. Goal: faster builds and less disk pressure than the old Rust workspace, with safe concurrent execution and a single Go deployment binary.

## Scope and acceptance

- Rebuild behavior from the Tetik documentation and tests; it is **not** a syntax translation.
- Do not assume the 2026-11-13 design matches the 2026-11-18 implementation. Reconcile with ADRs, STATUS and tests.
- Keep all runtime modes disabled until reviewed separately. In particular, no real-money trading as a migration shortcut.
- Preserve external data formats, risk denial reasons, precision boundaries, fixed-point accounting, SQLite integrity, prompt cache semantics, replay reproducibility and resource limits.
- Deploy one Go binary with independent supervised commands for core, watchdog, shadow, archive, dataset and radar.
- The old `tetik` repo remains available for reference; do not modify its safety code to simplify the rebuild.

## Implement in vertical milestones

| Milestone | Scope | Gate |
| --- | --- | --- |
| G00 | Source snapshots, contract inventory, ADR reconciliation, baseline metrics | Document versioned source and unresolved design decisions |
| G01 | Go module, CLI fail-closed routing, CI, fixed-point value types | Tests and race checker green; no trading paths |
| G02 | Clock, events, deterministic canonical JSON, TOML configuration | Golden JSON and error/rounding vectors |
| G03 | Ledger/SQLite and replay storage; read-only migration validation | Backup, crash/restart and compatibility tests |
| G04 | Market feed, history, indicators, radar scoring | Replay fixtures and bounded concurrent I/O |
| G05 | Model APIs, agent, memory, prompts, desk and console | Contract, budget, prompt-injection and outage tests |
| G06 | Guard policy, simulated exchange, protected demo execution | Owner-reviewed deny matrices, stop/halt and idempotency fault tests |
| G07 | Shadow and paper trading, watchdog isolation, systemd units | Soak tests and independent incident drills |
| G08 | Build/deploy tuning, documented cutover and rollback | Explicit operator go/no-go |

## Known unresolved issues from legacy

The original implementation has important P1 issues (#110 maintenance-margin distance, #114 late chase, #122 profit-lock trailing stop and #127 tilt/condition integration). Treat these as required regression scenarios; do not silently copy the older unsafe/unfinished semantics.

Historical radar performance was negative out of sample in the documented 2026-11-17 snapshot. No profitable trading edge is assumed, and paper evidence is required for strategy promotion.

## Initial performance evaluation

Measure warm/cold builds separately on a named host; record CPU/RAM, Go version and build cache footprint.

```sh
/usr/bin/time -v go build -o bin/tetik ./cmd/tetik
/usr/bin/time -v go test ./...
du -sh "$(go env GOCACHE)" ./bin
```

Warm incremental build under 3 seconds is a **target**, not an accepted fact. Capture comparable Rust baseline before claiming an improvement.

## Offline learning-rule lab (`internal/lab`, `cmd/lab`)

The offline lab harness lives in `internal/lab` with the `lab stage-b` command. It uses only the Go standard library plus the read-only exported `learning.Confidence` function: no exchange, network, LLM or new dependency. Approved plans are `docs/lab/000-plan.md` through `003-plan.md` and their SHA-256 hashes are enforced by `TestPlanHashesMatchHASHES`. Stage B runs experiments 000, 001a, 001b, 002 and 003 (001c stays BLOCKED until an episode dataset is provided), appends one audit line per seed run to `docs/lab/trials.jsonl`, and writes deterministic results plus reports under `docs/lab/`.

## Condition gate without sleep rows

`[condition] require_sleep = false` and `losing_streak_cooldown = "24h"` let the paper Trader enter without `sleep` session rows and end the losing-streak lock 24 hours after the newest loss. Without the two keys the gate keeps the Rust behavior that the golden fixtures record. The decision is in [ADR 0013](adr/0013-condition-gate-without-sleep.md).

## Paper loop resilience

A public feed failure (transport error, HTTP 429 or 5xx, stale candle) and a model provider error no longer end a paper run. Both retry with the backoff in `[resilience]`, while the owner halt and the status file keep the five-second rhythm. A billed but unusable model reply is still charged to the budget; without usage data the model stays disabled. Missed 1m candles are applied in order, so stops and targets are still checked, and they never fill a pending entry. A gap above `max_backfill_candles`, malformed data, and checkpoint or ledger errors still stop the run. `deploy/systemd/tetik-paper.service` is a unit for this mode; it is not installed by any command.

## Edge detectors (`internal/edge`)

`edge.Detect` finds the two setups of `docs/lab/004-plan.md` on 1h or 4h bars built from e8 5m bars and labels each signal with nine conditions. It is pure research code: standard library only, no outcome, network, database or trading path. Missing input is nil, and any gap in 5m data restarts all state of that symbol. `TestDetectTruncation` guards against lookahead.

## Edge episodes, Stage A plan (`lab episodes`)

`lab episodes plan` ranks the universe from `1d` candles before each quarter, runs the detectors, and writes every signal, its conditions and the 72 candidates to a new SQLite file in one transaction. It fails when a needed month is missing, and lists symbols that holes in the daily archive keep out of the universe (ADR 0016). `lab episodes digest` prints one SHA-256 of the content and `lab episodes counts` writes `docs/lab/004-counts.md`. None of them computes a fill or a profit.

## Lesson recall follows rule R3

The Trader sees a lesson only after `tetik lessons import` has read a confirmed Stage D result of an approved plan. The evidence counters are information for the owner and no longer reach the prompt. `tetik lessons revoke` hides a lesson again. See `docs/adr/0014-r3-memory-rule.md`.

`lab episodes settle --split discovery` simulates every armed discovery signal with pessimistic fills, stores the outcomes, checks the Stage A gates and draws 40 charts to `var/lab/review/`. The charts end at the decision, and `docs/lab/004-stage-a.md` shows counts only. Other splits are refused, and no price after 2025-12-01 is read. A trade that runs into missing data has no result but still blocks later signals until its latest possible exit. An order with a hole before any known fill blocks nothing. A single lost funding settlement is found and gives no result; two lost ones with one between them look like a new funding interval and are not found.

## Rule R3 calibration, Stage B (`lab edge calibrate`)

`lab.EvaluateR3` judges the 72 candidates of plan 004 with one mean per day or week as the unit and Benjamini-Hochberg over the whole family. `lab edge calibrate` measures its false-alarm rate on the settled discovery trades after rotating the labels. It never evaluates the real labels. It must not be run on real data before the owner has checked the Stage A charts.

## Discovery and holdout, Stages C and D (`lab edge discover | holdout`)

`lab edge discover` judges the real labels once, only after Stage B has passed on the same episode digest. Take candidates must also beat 20 random entries per trade in the same symbol, side and month. `lab edge holdout` opens the holdout once, for exactly the survivor list whose hash the owner approved, and never without survivors. The seal is not broken when more than 10% of the holdout signals lack data (limit approved by the owner on 2026-12-23). A run that was interrupted is finished by repeating the same command from the same commit on the same database file. Never replace the database file of an interrupted run. Neither has been run on real data. An agent must not run them without the owner's approval.

## Paper daily loss limit

The 12% policy loss limit in paper mode compares the result since 00:00 UTC, PnL minus fees, with the balance (`RealizedDay` in the paper checkpoint). It used to compare the lifetime PnL without fees. A checkpoint written before this change starts the current day at zero.

## Paper Trader wakes

The paper loop still reads 1m candles every five seconds and applies stops, targets and the breaker on each one. It calls the model only at startup, on the closes in `[wake] on_close` (1h and 4h), and after a fill, an exit or a cancelled order. Missed closes give one wake. A wake waits up to three minutes for a missing timeframe, and two cancelled orders in a row give one wake. Observation-only mode follows the same closes. The dossier now has 1h and 4h structure with their own level ids. `--paper-tools` uses `prompts/trader_paper.md`, which names only the tools that exist.

## Next coding task

Finish G00 source inventory, record goldens from Rust, and add Clock/serialization + config parsing as independent tested Go packages. Do not start exchange order submission before the guard and demo safety review.
