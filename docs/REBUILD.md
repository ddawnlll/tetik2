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
The model client identifies itself with `User-Agent: tetik-llm/0.1` and sends one stable random `x-opencode-session` per client. OpenCode Go rejects generic HTTP-library agents and requests without a session header.

## Edge detectors (`internal/edge`)

`edge.Detect` finds the two setups of `docs/lab/004-plan.md` on 1h or 4h bars built from e8 5m bars and labels each signal with nine conditions. It is pure research code: standard library only, no outcome, network, database or trading path. Missing input is nil, and any gap in 5m data restarts all state of that symbol. `TestDetectTruncation` guards against lookahead.

## Edge episodes, Stage A plan (`lab episodes`)

`lab episodes plan` ranks the universe from `1d` candles before each quarter, runs the detectors, and writes every signal, its conditions and the 72 candidates to a new SQLite file in one transaction. It fails when a needed month is missing, and lists symbols that holes in the daily archive keep out of the universe (ADR 0016). `lab episodes digest` prints one SHA-256 of the content and `lab episodes counts` writes `docs/lab/004-counts.md`. None of them computes a fill or a profit.

## Lesson recall follows rule R3

The Trader sees a lesson only after `tetik lessons import` has read a confirmed Stage D result of an approved plan. The evidence counters are information for the owner and no longer reach the prompt. `tetik lessons revoke` hides a lesson again. See `docs/adr/0014-r3-memory-rule.md`.

## Paper daily loss limit

The 12% policy loss limit in paper mode compares the result since 00:00 UTC, PnL minus fees, with the balance (`RealizedDay` in the paper checkpoint). It used to compare the lifetime PnL without fees. A checkpoint written before this change starts the current day at zero.

## Paper Trader wakes

The paper loop still reads 1m candles every five seconds and applies stops, targets and the breaker on each one. It calls the model only at startup, on the closes in `[wake] on_close` (1h and 4h), and after a fill, an exit or a cancelled order. Missed closes give one wake. A wake waits up to three minutes for a missing timeframe, and two cancelled orders in a row give one wake. Observation-only mode follows the same closes. The dossier now has 1h and 4h structure with their own level ids. `--paper-tools` uses `prompts/trader_paper.md`, which names only the tools that exist.

## Demo entry (`core --demo-entry`)

One path opens a demo position: `runtime.demoEntry` calls `execution.Executor`, which calls `binance.DemoExecution` (ADR 0015, path A). The order comes from the owner's flags, never from a model. The command reads balance, day result, candles and quote from the demo exchange, asks the owner to type `yes` for each of the first ten trades, and then checks everything again. It cancels the entry at the maker timeout, protects every fill, removes the leftover stop or target, and copies the closed trade to `var/demo/ledger.sqlite` for the condition and tilt rules.

- An error before the order leaves the process refuses the entry. An unknown result, a stop that is not confirmed, or evidence that stays inconsistent for 1.5 seconds also halts all later entries, also after a restart.
- After a fill, the code protects the position that the account really shows. If the account stays unreadable while filled lots have no known stop, or the stop is refused, it sends a reduce-only close. A stop signal (Ctrl-C) ends the command only when a reading proves that the position has its stop, or after two minutes with a clear error.
- A trade that ends with a halt is an error, also when the account is flat.
- `core --demo-halt` lets the owner halt a running demo command. It needs no credentials: the entry is cancelled, the stop stays, and new entries are refused.
- An order that the exchange does not know stays blocked. `core --demo-clear` is for the owner: it clears both halts, and drops such an order by name after one minute on a flat and empty account.
- All demo commands use `var/demo` and only `TETIK_DEMO_API_KEY` and `TETIK_DEMO_API_SECRET`. The first use of an account is pinned to its directory in `~/.local/state/tetik` (or `$XDG_STATE_HOME/tetik`); another directory is refused. Every request checks the host first.
- Fees and results have up to eight decimals. They are rounded to micro-USDT against the account, including the wallet balance, unrealized profit and income in the risk evidence (`guard_source.go`). Amounts below one micro-USDT are rounded, not refused.
- `[demo] poll_ms` is 1000, not the 500 proposed in the ADR: one cycle reads five endpoints, and together with the watchdog 500 ms would come close to the request limit.
- After every complete and successful supervision cycle it renews `var/heartbeat`. No timer does this, so a stuck or failing process looks dead. `watchdog --demo` then cancels the resting `ent-*` orders after 30 seconds and keeps the stops. If the file cannot be written, a new entry is refused, but an open trade is still protected. Start the watchdog first, with the same file.
- Everything was tested on a local fake exchange only. Nothing was sent to Binance.

## Embedded Web Console (`web/`, `internal/operator/webui.go`)

`tetik console` serves a Preact + TypeScript web interface embedded from `web/dist` via `web/embed.go` so `go build` requires no Node toolchain. Static files and SPA routes (`/`, `/radar`, `/coin/:sym`, `/kaynaklar`, `/masa`, `/gecmis`, `/ayarlar`) open without a token under a strict `default-src 'self'` CSP with locally bundled Libre Franklin fonts and SVG logos. Every `/api/*` endpoint continues to require `Authorization: Bearer`; operators can authenticate with `KASA_USER` + `KASA_PASSWORD` via rate-limited `POST /api/login` (issuing an ephemeral 12-hour in-memory Bearer token revocable via `POST /api/logout`) and/or a static `KASA_TOKEN`. `GET /api/notifications` derives bounded incremental alerts from existing ledger tables and shadow freshness without changing the DB schema, and `POST/DELETE /api/devices` tracks optional push registrations in memory (`push_relay: "none"` by default). The page holds the session token in `sessionStorage` only. It keeps no API key. `/?demo` opens the offline reference fixture without network requests; default live mode polls existing endpoints every 5 seconds while visible, dims stale (>90 s) or disconnected values with age, keeps unbacked sections visible but disabled with a reason, and exposes no exchange write paths.

### API key setup and icons

`console --secrets-dir DIR` adds `GET /api/setup` and `POST`/`DELETE /api/setup/{id}`, used by the setup window under Ayarlar. It stores model keys in `model.env` and Binance demo keys in `binance-demo.env`, both in systemd `EnvironmentFile` format, and never returns a value. Live keys are not accepted. The window opens by itself once per browser while no key is stored. See [ADR 0021](adr/0021-console-credential-store.md).

Interface icons come from `lucide-preact` (ISC, exact version), bundled into `web/dist`; coin and brand logos stay local SVG files.

## Android Client (`android/`, `docs/android.md`)

A native Kotlin Android app wraps `web/dist` via `WebViewAssetLoader` under the same strict CSP, adds HTTPS-enforced remote server configuration, encrypts the ephemeral session token with Android Keystore (`AES/GCM/NoPadding`), and polls `GET /api/notifications` via `WorkManager` (15 min) plus an opt-in foreground service (30 s) with zero Firebase requirement. `PushProvider.kt` keeps optional cloud push pluggable. See [docs/android.md](android.md).

## Next coding task

Finish G00 source inventory, record goldens from Rust, and add Clock/serialization + config parsing as independent tested Go packages. Do not start exchange order submission before the guard and demo safety review.
