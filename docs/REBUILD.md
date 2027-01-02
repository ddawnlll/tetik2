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

`lab episodes settle --split discovery` simulates every armed discovery signal with pessimistic fills, stores the outcomes, checks the Stage A gates and draws 40 charts to `var/lab/review/`. The charts end at the decision, and `docs/lab/004-stage-a.md` shows counts only. Other splits are refused, and no price after 2025-12-01 is read. A trade that runs into missing data has no result but still blocks later signals until its latest possible exit. An order with a hole before any known fill blocks nothing. A single lost funding settlement is found and gives no result; two lost ones with one between them look like a new funding interval and are not found.

## Rule R3 calibration, Stage B (`lab edge calibrate`)

`lab.EvaluateR3` judges the 72 candidates of plan 004 with one mean per day or week as the unit and Benjamini-Hochberg over the whole family. `lab edge calibrate` measures its false-alarm rate on the settled discovery trades after rotating the labels. It never evaluates the real labels. It must not be run on real data before the owner has checked the Stage A charts.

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

### Radar, desk and news panels

`tetik desk --dir DIR` runs the advisory desk on 1h closes and `tetik news-sync --db FILE --every 10m` archives public RSS headlines. The console shows them with `/api/board`, `/api/desk/{id}` and `/api/posts`. `--radar-report FILE` adds `/api/radar` from the report of `radar live`, and `--market-data` adds `/api/candles`, a cached proxy for public 5m candles. `/api/activity` lists the Trader's recorded notes and model outages. A used-up provider plan is reported as `provider_quota` with its reset time, in the paper state, the ledger and the console banner. None of these has order authority. See [ADR 0022](adr/0022-advisory-desk-and-news.md) and the units in `deploy/systemd/`.

### Gemini app gateway as model provider

[ADR 0023](adr/0023-gemini-app-gateway.md) adds provider `gemini-app`. The paper Trader uses `gemini-neon` and the desk `gemini-helium` through a gateway on loopback. A call budget replaces the money budget because the gateway only estimates tokens. `trader_deepseek` keeps the OpenCode Go setup.

## Android Client (`android/`, `docs/android.md`)

A native Kotlin Android app wraps `web/dist` via `WebViewAssetLoader` under the same strict CSP, adds HTTPS-enforced remote server configuration, encrypts the ephemeral session token with Android Keystore (`AES/GCM/NoPadding`), and polls `GET /api/notifications` via `WorkManager` (15 min) plus an opt-in foreground service (30 s) with zero Firebase requirement. `PushProvider.kt` keeps optional cloud push pluggable. See [docs/android.md](android.md).
## Quant review P0–P2 architecture & safety fixes (2026-12-29)

- **Profit-locking stops and non-widening enforcement (`docs/adr/0018-profit-lock-stop-and-non-widening.md`):** `guard.management` (`set_stop`) now uses the ADR 0009 two-case integer bound (losing-side and breakeven stops bounded against entry; strictly profit-locking stops bounded against current market price) and denies stop widening (`stop_widening_forbidden`) when `Account.Stop > 0`. `protection.Protected` recognizes breakeven and profit-locking triggers (preventing the watchdog from overwriting them with a crash stop), and `protection.AdjustAt` / `StopForAt` add mark-aware non-widening adjustment while preserving existing zero-mark demo entry behavior until separately owner-approved.
- **Shared simulation & cost contract (`internal/sim`):** Pure-integer pessimistic fill/exit engine (trade-through limits, no target on fill bar, stop checked before partial and target, breakeven armed for the next bar, ceiling-rounded fees, adverse stop slippage, integer funding cashflow, order TTL vs signal validity, post-exit path MFE/MAE tracking for Experiment 007 exit policy comparisons, and Experiment 005 fill-quality/adverse-selection evaluation). `internal/radar/book.go` now checks stops before partials inside the same bar; `internal/runtime/paper.go` suppresses fill-bar targets, accounts for configured fee schedules, stop slippage, and funding cashflow, and writes enriched episode details to `go_paper_episode_detail` (schema stays 0005).
- **Realizable risk, tick daily breaker, and small-account feasibility (`internal/guard`):** `Preflight.Grant` enforces realizable risk (price distance + fees + stop slippage + funding buffer <= budget) when balance and risk policy are supplied; `guard.EvaluateFeasibility` computes exact integer lot feasibility without rounding up; `Gate.CheckDailyBreaker` trips the 25% daily breaker on every 1m candle tick in paper mode and cancels resting entries while keeping open positions protected.
- **Real taker order flow & calibrated radar research (`internal/runtime/feed.go`, `internal/signals/flow.go`, `internal/radar`):** Binance kline field 9 (`takerBuyBaseAssetVolume`) is parsed fail-closed and used by `signals.Flow` to compute true aggressive taker volume delta (`2*takerBuy - volume`) and price-vs-CVD divergence, explicitly labeling fallback candle-body CVD as `proxy: true`. `radar.Candidate` explicitly marks heuristic scores as uncalibrated (`score_kind: "heuristic_points"`, `calibrated: false`), paired with `radar.CalibrateEmpirical`, `radar.FitLogistic`, and the Experiment 006 `radar.ScanRSBreakout` (beta-adjusted RS + 6h compression breakout) module.
- **Scoped memory, LLM governance, async protection & A/B/C paper comparator (`internal/learning`, `internal/runtime`, `config/models.toml`, `prompts/`):** `ImportStageD` records structured append-only metadata in `go_lesson_meta` (tagging `btc_aligned` as `universe="altcoins"`); BTCUSDT recall filters universe and `[ValidFromMS, ValidUntilMS]` before applying limits, and `shadow.wake` refreshes `s.thread[0]` on every wake so revoked lessons vanish immediately. `shadow` enforces one mutating tool per wake, forwards configured `reasoning_effort`, loads per-model pricing (`deepseek-v4.1-flash` vs `muse-ember-1.1`), hashes the effective prompt including recalled lessons, logs `shadow_model_drift`, and runs live wakes asynchronously off the 5s candle protection loop (releasing `s.mu` across external HTTP calls and canceling in-flight wakes cleanly on shutdown). Added `muse-ember-1.1` config, `prompts/trader_candidate.md`, `prompts/schemas/paper_decision.json` (`ValidateCandidateDecision`), and `ComparePaperArms` (locked A / A-delayed / B / C comparator with multi-day block-bootstrap 95% CI).
- **Round 2 quant audit completion & offline CLI exposure (`internal/runtime`, `internal/llm`, `internal/signals`, `internal/radar`, `internal/sim`, `internal/learning`, `prompts/`, `cmd/lab`):**
  - `shadow.poll` fails closed on `CheckDailyBreaker` errors (canceling pending entries, halting, and skipping wakes even when no pending order exists) and settles crossing 8h UTC funding boundaries (`00:00`/`08:00`/`16:00` UTC, fetching with `s.mu` released) before applying candle exits between wakes.
  - `tetik shadow` adds opt-in `--role`, `--candidate-mode` (strict `ResponseFormat` JSON Schema + `ValidateCandidateDecision`, zero trading tools, fail-closed on truncation/ungrounded fields), `--stop-slippage-bps`, `--min-trade-through-bps`, `--target-maker`, and `--pending-ttl`, plus safe `{% include %}` template expansion (`loadPromptTemplate`). Added wire-level LLM contract tests (`internal/llm/client_test.go`) and separated quota-vs-cash subscription accounting (`llm.PlanCostModel` / `CostBreakdown`) that never double-charges included quota.
  - Parsed optional `bidQty`/`askQty` from `/fapi/v1/ticker/bookTicker` (`signals.OrderBookTop` spread bps & top-of-book imbalance ppm), added `signals.DossierProvenance` (`event_time_ms`, `observed_time_ms`, `source`, `quality_flags`), and implemented Strategy B (`radar.ScanSweepFlow`: liquidity sweep + real taker absorption + CVD divergence + BOS, fail-closed when real taker volume is absent).
  - Marked `radar.TradePlan` explicitly as `"target_scenario_uncalibrated"` with optional `Empirical` attachment, added `radar.SimulateWithFunding` reporting `FundingIncluded`, and suppressed optimistic same-bar target fills on passive limit fills in `radar/livepaper.go`.
  - Replaced raw `int64` multiplication products with `big.Int` in `internal/sim/exits.go` and `internal/runtime/ab_compare.go`, added Section 7/8 operational metrics (`LatencyP95MS`, `ToolErrorRatePPM`, `FillRatePPM`, `FeeSharePPM`, `RecoveryDays`, `RuinBreached`/`InfeasibleCapitalSkips`), Bonferroni multiple-comparison adjusted bootstrap CIs, and `StressComparePaperArms` (2x slippage, taker on target, adverse funding, correlated BTC-shock altcoin stress).
  - Implemented the append-only candidate journal (`go_candidate_journal` + `go_candidate_shadow_outcome`), Stage 1 blind review (`go_review_blind`), Stage 2 unblinded 6-category error taxonomy (`go_review_unblinded`), and falsifiable offline hypothesis queue (`go_hypothesis_queue`) in `internal/learning/review_pipeline.go`, reconciled prompt thresholds across `prompts/`, and exposed strictly offline JSON subcommands (`feasibility`, `exp005`, `exp006`, `exp007`, `calibrate`, `ab-compare`) in `cmd/lab`.
- **Independent live-API & real-market verification (2026-12-29):**
  - Updated `config/models.toml` to the live OpenCode Go endpoint (`https://opencode.ai/inference/go/openai/v1`), verified `muse-ember-1.1` pricing (`$0.07/$0.35/$0.002` per MTok, `$60/mo` Go quota) and `deepseek-v4.1-flash` (`$100/mo` Go quota), switched `trader` role effort from `"auto"` (omitted) to explicit `"high"`, and raised `max_tokens` from hardcoded `1200` to `12288` (DeepSeek) / `16384` (Muse) after live smoke tests proved `1200` truncated 100% of Muse `max` calls (and `4096`/`8192` still truncated 1/20 real OOS candidates each). Raised LLM HTTP timeout to `90s` (safe under `asyncWake`) and `paper-tools` `maxTurns` from `4` to `8` (still 1 mutating action/wake).
  - Updated `internal/llm/client.go` to preserve `reasoning_content` / `reasoning_details` across multi-turn tool calls and parse `completion_tokens_details.reasoning_tokens`, `usage.cost`, and `usage.opencode.{billing_source,list_cost,allowance}`. Updated `shadow.recordUsage` to record real quota allowance separately from cash cost (`0` while covered by Go) in `shadow_usage_detail` events.
  - Added read-only `check_feasibility` tool in `paper_tools.go`, fixed `place_order` post-adjustment directive lot check to inspect `order.Lots`, injected `now_ms`, `suggested_expiry_ms`, and `feasibility_min_stop` into observations, and added `Target3R` to `radar.SweepFlowCandidate`.
  - **Empirical caveat (18m real Binance data, 20 symbols, IS 12m / 72h embargo / OOS 6m Jul–Dec 2026, zero look-ahead):** Strategy B (`radar.ScanSweepFlow`, real taker flow) was the only candidate profitable in both IS and OOS (`3R/48h`: IS `+0.123R`, OOS `+0.166R`, 18m `n=412` `+57.4R`, `p=0.035`; candle-body proxy produced only `+15.8R`, `p=0.239`). Note the secular bear regime (BTC `$113.8k -> $49.0k`), which amplified short performance (`+64.0R`, `p=0.006`) vs long (`-6.7R`). Live trading remains disabled; no sustainable edge across bull/range regimes is proven yet.
- **Mixture-of-Experts (MoE) architecture & 3.5-year multi-regime validation (`internal/moe`, `prompts/trader_moe.md`, `prompts/schemas/moe_decision.json`, `cmd/lab moe-route`):**
  - Added causal `moe.ClassifyRegime` (`bull_trend`, `bear_trend`, `range_chop`, `high_vol_shock`), regularized `moe.RouterWeights`, `moe.Allocate` (volatility targeting, drawdown throttle, hard per-trade/total-open/same-side cluster caps, hard-capped fractional Kelly), `moe.ValidateExpertAction` / `ResolveOrFallback` (Steward/FinPos hybrid active management + mechanical bracket fallback), and `moe.SimulatePortfolio` wired into `cmd/lab moe-route`.
  - Validated across 3.5 years of real Binance data (15 symbols, 30,648 1h bars/symbol, 2023-07 to 2026-12): slow daily `TSMOM(20,60)` + delta-neutral funding carry outperformed every 1h strategy in both bull and bear regimes (`70% TSMOM VT35% + 30% Carry`: `+85.1%` total, `+1.59%/mo` geometric, `15.9%` max DD, Sharpe `+1.28`, `H1=+1.69%/mo`, `H2=+1.69%/mo`, positive every calendar year; `70%` at `2x` cost: `+78.8%`, Sharpe `+1.21`). The `+10%/mo` geometric target is NOT achievable without violating hard drawdown/risk ceilings.
- **Independent 5-year survivorship-free multi-asset discovery, Kyle's Lambda order-flow engine, and Risk-Parity MoE (`internal/moe/kyle_flow.go`, `internal/moe/risk_parity.go`, `cmd/lab kyle-scan`, `cmd/lab moe-parity`):**
  - Independently challenged the 15-major baseline on a 249-symbol survivorship-free Binance USDT-M + Spot + Funding + Premium Index dataset (2022-01..2026-11, including delisted contracts such as LUNA/FTM/MATIC and excluding non-crypto stock/ETF/commodity perps per ADR 0016; strict splits: Discovery 2022-07..2024-12, Embargo 7d, OOS-1 Validation 2025-01..2025-12, Embargo 7d, Untouched Holdout 2026-01..2026-11).
  - Discovered and holdout-verified **Slow Multi-Horizon Kyle's Lambda Order Flow** (`ComputeKyleFlowWeights`: 7d/14d/30d normalized net taker dollar volume / 30d ADV across dynamic Top-80 crypto perps >= \$5M/day ADV, exact iterative `[1, beta]` dollar- & BTC-beta-neutral projection, no-trade buffer, fail-closed on missing real taker volume), **Two-Tier Spot-Perp Cash-and-Carry** (`SelectCashCarryLegs`), and **Causal Risk-Parity / Fixed-Budget MoE Allocation** (`AllocateRiskParityMoE`, hard gross cap `<= 2.5x/3.0x`, monotonic DD throttle + 20% hard halt).
  - **Untouched 2026 Holdout & 53-month verification (20 bps RT conservative taker / 40 bps 2x stress / 6 bps maker, exact funding, 1-bar lag, zero lookahead):**
    - Previous 15-major `TSMOM(20,60)` lost `-4.5%` over full 53m (`Sharpe 0.16`, `Max DD 62.7%`, negative 2022–2024).
    - `FINAL_2_PERP_ONLY_MoE_2.5x` (100% USD-M Futures: Total-Market Kyle Flow MN + Broad Top-60 Trend): 53m `+468.7%` (`+3.33%/mo` taker / `+3.88%/mo` maker, `Max DD 14.6%`, `Sharpe 1.81 / 2.08`, `DSR 0.914`, 5/5 positive years; Untouched 2026 Holdout `Sharpe 1.72` / `2x-cost 1.26` / `Maker 2.06`, `DD 9.8%`).
    - `FINAL_4_UNIFIED_GROWTH_MoE_3.0x` (`30%` Cash-Carry + `50%` Kyle Flow MN + `20%` Broad Trend): 53m `+482.9%` (`+3.38%/mo` taker / `+3.98%/mo` maker, `Max DD 13.8%`, `Sharpe 2.10 / 2.44`, `DSR 0.977`, `95% CI [1.19, 2.97]`, 5/5 positive years; Untouched 2026 Holdout `Sharpe 1.97` / `2x-cost 1.45` / `Maker 2.35`, `DD 6.4%` while BTC fell `-34.4%`).
    - Standalone `FINAL_1_KYLE_MN` reached `+1,057.1%` over 53m (`+4.73%/mo` taker / `+5.00%/mo` maker, `Sharpe 2.14`, `DD 24.1%`, surviving 12h execution delay and 60 bps RT stress). Live exchange writes remain disabled; paper/shadow soak testing is required prior to any owner approval.
- **Phase 2 autonomous quant research, return audit, small-account realism, and multi-symbol forward paper comparator (`internal/moe/paper_comparator.go`, `internal/runtime/moe_paper.go`, `cmd/tetik moe-paper`, `cmd/lab moe-paper-replay`, `docs/RESEARCH_HANDOFF.md`):**
  - Audited all Phase 1 return identities (fixing a 1-day final-bar `EquityCurveDaily` alignment drift in `RunCashCarryTwoTier`) and mathematically reconciled the `FINAL_1_KYLE_MN` 2026 gap (`+32.83%` cold standalone vs `+56.89%` warm continuous) to path-dependent step-cliff DD throttling (`DDThrottle=OFF` converged to `+54.84%` vs `+59.22%`).
  - Added read-only multi-symbol forward paper comparator `tetik moe-paper` (plus offline `lab moe-paper-replay`) running `kyle_standalone`, `perp_only_moe`, and `unified_growth_moe` simultaneously on identical closed 1h public Binance Futures + Spot feeds, live `MIN_NOTIONAL`/`LOT_SIZE` quantization, exact funding settlements, `12%` daily loss breaker, restart-safe atomic state (`state.json`, `comparison.json`, `steps.jsonl`), and `exchange_writes = 0`.
  - Executed Phase 2 discovery and sealed OOS-1 (`2025`) / Untouched Holdout (`2026`) verification across realistic passive maker fills (OHLC trade-through + adverse selection), real `Binance <-> Hyperliquid <-> Bybit` cross-venue funding/basis arb (`Full 35m Maker Sh 7.98, +22.9%, DD 0.4%`, compressing from `2024` to `2026` and requiring maker-only execution), Deribit hourly DVOL VRP gating (`+1.1` to `+2.8` Sharpe lift over unconditional placebo in all 3 splits), post-listing shorts (falsified OOS), settlement-clock avoidance (falsified IS), DeFiLlama causal fee growth (falsified HO26), and exact `$20/$100/$500/$1,000` live `exchangeInfo` feasibility tests (`$20` infeasible, `$100` fragile, `$500` minimum viable, `$1,000` clean). Full institutional memory recorded in [RESEARCH_HANDOFF.md](RESEARCH_HANDOFF.md).
- **Phase 3 exact `$100.00 USDT` micro-account architecture & real-time forward paper validator (`internal/moe/micro100.go`, `internal/runtime/micro100_paper.go`, `cmd/tetik micro100-paper`, `cmd/lab micro100-replay`):**
  - Redesigned the multi-symbol engine specifically for exact `$100.00 USDT` starting capital (never scaling down large-account results): optimal position packing (`K = floor(sideUSD / $11.50)`, `7-8L + 7-8S` at `$100` scaling smoothly across 5 equity tiers up to `22L+22S` at `$400+`), dynamic `MIN_NOTIONAL` tier eligibility (automatically excluding `$50` BTC and `$20` ETH at `$100`, unlocking ETH at `$200+` and BTC at `$400+`), single-stage pre-trade netting + `$7` dust compaction, causal 20-22% vol-targeting, smooth continuous DD scaling, intra-bar `High`/`Low` `20%` catastrophic squeeze stop + `15 bp` stop slippage, `1.0%` MMR cross-margin liquidation checks, ADV-tiered slippage (`7-25 bps/side`), and direct daily USD LLM cost-drag accounting.
  - Sealed OOS-1 (`2025` fresh `$100`) and Untouched Holdout (`2026` fresh `$100`) validation proved a crucial capital-physics boundary: fast `72h` flow (`12h` rebal) compounded `$100 -> $1,320` (`BinMk`) / `$2,442` (`HLMk`) over 53m once diversified past `$400` (`+47%` in 2026 from `$896`), but failed cold at `$100` in 2026 (`$67`, `5` positions). By contrast, slow (`7d/14d/30d`) `MICRO100_2_OptSlow_MetaMoE` (`$100 -> $712` Taker / `$832` BinMk / `$1,108` Hybrid over 53m, `0` liq, `0.0%` MC ruin, `MinEq $96.72-$97.87`) and cash-optional `MICRO100_1_CashOpt_DispKyle` (`27%` in 100% USDT cash, `$100 -> $701` Hybrid, `0%` ruin) remained profitable across IS, 2025 OOS-1, and untouched 2026 Holdout on all 4 execution models. LLM cost audit proved `$5/mo` API fees bankrupt a `$100` account (`$0.00`), requiring `$0/mo` pure deterministic Go execution at `$100`.
  - Wired `tetik micro100-paper` (read-only public Binance Futures + Spot live OHLC + real taker flow, `exchange_writes = 0`, live smoke verified with `0` `MIN_NOTIONAL` rejections) and `lab micro100-replay`, enforcing slow multi-horizon at `< $400` and unlocking `72h` multi-speed only at Tier 3+ (`>= $400`). See [RESEARCH_HANDOFF.md](RESEARCH_HANDOFF.md) Section 0.
- **Phase 4 autonomous AI Trader, persistent dynamic Expert Registry, causal SQLite memory, and real-LLM `$100.00` arena (`internal/experts`, `internal/memory`, `internal/aitrader`, `internal/arena`, `cmd/tetik ai-arena`, `cmd/tetik ai-paper`):**
  - Built a modular 9-expert Registry with continuous causal shadow tracking (`kyle_slow_mn`, `rs_leaders_mom`, `kyle_fast_72h`, `broad_trend_60`, `funding_crowd_fade`, `range_mean_revert` [falsified control], `cash_carry_2t`, `low_vol_defensive`, `cash_reserve`) and smooth Bayesian `DynamicMathMoEWeights` (beat static `algo_optslow_baseline` on 23m real data: `$693.25` / Sharpe `3.27` vs `$641.25` / Sharpe `2.78`, `0` liquidations, `$0/mo` LLM cost).
  - Built persistent causal SQLite AI memory (`internal/memory`) pre-seeded with 13 Phase 1–3 research findings & falsified traps plus `trade_episodes`, append-only `reflections`, evolving `playbook_notes`, and append-only `strategy_hypotheses`.
  - Built 14-tool autonomous DeepSeek V4.1 Flash (`high`), Muse Ember 1.1 (`max`), and Hierarchical Council agents (`internal/aitrader`) with real OpenCode Go gateway billing (`usage.opencode.list_cost`, dual gross/net-of-LLM equity) and verified `15/15` real wakes (`129` real API calls, `0` fallbacks, `<$0.10` total cost) on `2026-08..11` alongside `tetik ai-paper --once` (`exchange_writes = 0`). See [RESEARCH_HANDOFF.md](RESEARCH_HANDOFF.md) Section 0A.

## Next coding task

Finish G00 source inventory, record goldens from Rust, and add Clock/serialization + config parsing as independent tested Go packages. Do not start exchange order submission before the guard and demo safety review.

## Supervised AI paper and comparison evidence

The [paper operations guide](AI_PAPER.md) supersedes the Phase 4 launch instructions for continuous operation. [ADR 0019](adr/0019-ai-paper-isolation.md) keeps the multi-symbol experiment isolated from signed execution. The previous research benchmarks predate changes to selection, billing, stop handling, exposure limits, wake scheduling and fill simulation.

The forward worker now commits portfolio state, expert prices, a reconciliation record and memory in one SQLite transaction. It compares a DeepSeek-led paper arm against static and dynamic references. Unknown or ineligible expert allocations are refused. The paper supervisor can stop the worker independently and supplies no exchange signing credentials.

On 2026-12-29 two local deterministic replays produced identical summary output over 2,928 hourly steps. The static arm ended at 144.3474 simulated USDT with 9.4002% maximum drawdown. Dynamic Math MoE ended at 116.1581 with 16.1154% maximum drawdown. Neither liquidated. These numbers describe one historical simulation and do not establish an AI advantage.

```sh
go run ./cmd/tetik ai-arena --start 2026-08-01 --end 2026-11-30 --step-hours 1 --max-symbols 40 --muse=false --deepseek=false --council=false
```

The replay requires the local research archive. The live provider smoke included one DeepSeek and Muse council review on a separate three-day historical sample and one-hour public paper comparisons. Single-close results measure initial exposure and fees. No long-duration soak or production approval is implied.

### Paper tool and protection contract checks

[ADR 0020](adr/0020-paper-refusals.md) maps the 17 former unconditional failures to executable fixtures. CI runs all packages without the refusal exclusion. BTC shadow requires a fresh level-based preflight and validates pending IDs. Replay enforces reduce-only lifetimes and target fills. Execution reports a protection deadline miss separately from an unprotected fill. Review cause tags use an append-only companion table. No signed route was enabled.

The AI paper supervisor now also owns an exclusive watch.lock. The read-only ai-watch --status command probes both owners and checks HALT and report freshness. See [paper operations](AI_PAPER.md).

Forward model review intent is synced before provider I/O and checked against the committed wake on restart. The model client no longer repeats ambiguous gateway failures. See [recovery limitations](AI_PAPER.md).

AI replay timestamps now denote closed hours. Both adapters use the same BTC shock and trend classification. Stop evaluation requires contiguous position history and prices gaps at the first adverse crossing. See [the updated deterministic comparison](AI_PAPER.md#reproducing-the-hourly-reference-comparison).

Preview and commitment share allocation decoding, required exposure fields and stop validation. Duplicate keys, nulls, case aliases, and inconsistent cash and gross proposals are rejected before simulation.

### Independent paper settlement

Every historical and forward arm reconstructs settlement in rational arithmetic with integer nano-USDT reporting and a carried exact balance. The gate checks each component against the research book, rejects missing evidence and rechecks the risk state before forward commit and restart. UTC opening equity now includes the boundary mark and funding. See [settlement scope and revised replay evidence](AI_PAPER.md#cash-and-risk-verification). The research adapter remains separate from approved BTC exchange precision.

The SQLite forward journal now pairs every hourly report with an immutable previous-hour link, report digest and checkpoint digest in paper_receipts_v1. Startup scans history in one snapshot and each commit verifies the current head before invoking any review. Receipt failure rolls back checkpoint, report and memory writes together. Old histories without receipts are refused. This detects corruption under local trusted storage assumptions and does not authenticate against a privileged database rewrite.

### Review memory and regime changes

Wake decisions compare current conditions with the persisted decision regime. The previous hour alone cannot determine whether an event was reviewed during cooldown. Model inputs include a bounded structured same-regime history. Episode returns include the originating review charge. Seeded evidence uses the publication time of the handoff and seed commits. Earlier historical decisions cannot request those findings or expert evidence text. Later strategy design can still bias a replay. See [decision memory](AI_PAPER.md#decision-memory).

AI summaries expose the current decision state. An exhausted review budget latches cash on the next due review and clears the schedule. Hard halts and exhausted budgets settle the last elapsed episode after exit costs, then verify terminal memory on recovery. A provider failure and an exhausted budget remain separately observable.

A bounded historical integration exercise at 96618da used 40 symbols from 2026-08-02 through 2026-08-03, hourly, DeepSeek arm only with event council enabled and two wakes. Initial review took eight DeepSeek calls. A stop and a regime change overlapped in cooldown. Stop review took priority after twelve hours, with seven DeepSeek and eight Muse calls. One invalid preview was rejected before successful commitment. The two-wake limit forced later cash. This was a control-flow exercise, not an unbiased return comparison. The terminal-state reporting change was subsequently tested with a local capped fixture.

### Independent audit, fixes and local dashboard

An independent audit of commits `167684b..c87b012` confirmed the `$105.25 -> $137.66` static baseline jump came from experiment parameters (`80->40` symbols, `24h->1h` step, `maker->taker`), not from the accounting fixes. On the identical `80`-symbol, `24h`, maker settings, `d962622` gave `$105.25` and `c87b012` gave `$105.10`. On `40`-symbol, `1h`, taker, `BTWUSDT` alone contributed `+$23.85` of the `+$37.66` net gain (and lost `-$10.48` at `24h`). Multi-period checks show high path/start-date sensitivity (`2026-08-01..11-30` `40`-sym `1h` taker: `$143.94`, `2026-09-01..11-30`: `$80.18` hard-halted).

Fixes landed in this pass (all read-only / paper, zero exchange writes):

- `internal/arena/arena.go`: added `DeepSeekCouncilEscalation` (default `false` so `ai-arena` keeps the DeepSeek arm isolated from Muse; enabled only in `ai-paper`), added explicit fail-closed `MaxLLMBudgetUSDPerArm` (`--max-llm-usd`) enforced on both `LLMListUSD` and `LLMCostUSD` and validated on checkpoint recovery, stopped a single-symbol stop (`BlockedMS`) from force-liquidating unrelated healthy positions on the stop bar (blocking new exposure only), and added bounded `TradeHistory` and `WeightHistory` records.
- `internal/aitrader/agent.go`: guarded `len(reply.Choices) != 1` before indexing `reply.Choices[0]`.
- `internal/runtime/ai_arena.go` & `ai_watch.go`: added `--max-llm-usd` (default `0.50`/arm in `ai-arena`), cleared the stale SQLite transaction handle after `CommitPaper`, and wrote `dashboard_state.json` atomically without bloating append-only `paper_steps_v1` rows.
- `internal/runtime/dashboard.go`, `dashboard.html`, `cmd/tetik/main.go`, `scripts/ai-paper`: added a loopback-only, read-only embedded local monitoring dashboard (`tetik ai-dashboard`) and single-command `scripts/ai-paper [start [--no-llm]|dashboard|status|stop|halt]` lifecycle.

Re-running the real-LLM 5-way arena remains pending `OPENCODE_GO_API_KEY` in the launch environment; no LLM calls were stubbed or fabricated.


## Strategy B paper account and model choice (2027-01-01)

- `tetik radar sweep-replay` and `tetik radar sweep-paper` run the sweep strategy with one shared book on history and forward. The replay reproduces the 2025-07 to 2026-12 gain (+0.190R, n=467) but loses in 2023-07 to 2025-06 (−0.134R, n=518), so no lasting edge is shown. See [ADR 0024](adr/0024-rule-book-account-and-model-choice.md).
- Console: `--sweep-report` adds `/api/strategy` and the account comparison on Bugün; `--models-config` adds `/api/models` and the model picker in Ayarlar. A change needs no restart.

## Minute decision loop (2027-01-01)

`tetik shadow --paper-tools --scalp` asks the model for one decision on every closed 1m candle and prices the order itself. The tool loop refused entries as stale whenever a minute ended during a wake. Guard and preflight limits are unchanged. See [ADR 0025](adr/0025-minute-scalp-loop.md).

## Trend rule book (2027-01-02)

`--policy trend` for `radar sweep-replay` and `radar sweep-paper` adds a second rule book: signals only with BTC's 30-day trend, 5R target, 96h hold. It did not beat the base policy on unseen data (+0.021R against +0.025R) and runs only as a separate paper account. See [ADR 0026](adr/0026-trend-rule-book.md).
