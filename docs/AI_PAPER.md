# 100 USDT paper operations

From the repository root on macOS or Linux, export only the model credential `OPENCODE_GO_API_KEY` in the launch environment. The script does not source shell files. The provider receives market summaries, simulated account context and selected research or memory content. Keep secrets out of those inputs.

```sh
./scripts/ai-paper
```

This builds the Go binary and starts the supervisor in the foreground. In a second terminal use these commands.

```sh
./scripts/ai-paper status
./scripts/ai-paper halt
```

Status emits JSON with the last report, separate supervisor and worker lock probes and the halt state. It exits nonzero unless both exclusive locks are held, HALT is absent and the report passes the watchdog checks. This can occur during startup. Locks identify ownership, not progress. Inspect the report timestamp and arm risk flags separately. Ctrl-C requests ordinary shutdown. The halt command places a persistent HALT file. The supervisor checks once a second, signals the worker and allows ten seconds before killing it. Simulated positions remain in SQLite. No external orders exist. After reviewing the incident and confirming both processes have stopped, an operator may archive HALT and run the same start command. Never remove an unexplained halt to force a restart.

For a separate deterministic check without a model key, run `go run ./cmd/tetik ai-paper --once --dir var/ai-check`. Keep each configuration in its own directory. A legacy JSON checkpoint is refused. Preserve the old run separately.

## What each close does

* Each arm starts with 100 USDT. The static 65/35 slow Kyle and broad trend portfolio, Dynamic Math MoE and AI receive the same public snapshot. The feed ranks up to 40 contracts by default and retains held symbols. It requires BTC, sufficient closed history, funding and lot filters. Execution uses simulated taker costs. Forward maker mode is refused.
* The model sees the dynamic weights and can inspect the portfolio, market, experts, causal episodes and advisory notes. The allocation preview runs the rebalance function on a copy. Later changes to cash billing can change sizing. DeepSeek V4.1 Flash high handles normal reviews. A stop review, regime change or drawdown alert invokes DeepSeek and Muse Ember 1.1 max. A model has up to nine calls per review. The last two calls expose only the decision tool so the model can commit or correct a rejected proposal. The worker bounds a whole update to 15 minutes.
* Ordinary reviews wait for the longer of the configured interval (24 hours by default) and the model request (12–336 hours). Event reviews have a 12-hour cooldown. At eligibility the model compares the current regime with the one recorded at its last review. Sustained changes survive the cooldown and restart. Reversions before eligibility do not cause an extra event. A drawdown review additionally requires 48 hours since the last wake. Failures select cash with a 12-hour retry. The forward cap is 1,000 wakes per AI arm. Exhaustion denies further allocations when the next review is due. This limits calls. It does not bound dollar spend. The AI summary field `decision_state` distinguishes model cash, provider fallback, protection review, daily and hard halts, liquidation, and exhausted wake budget. `llm_fallbacks` counts failed model reviews only. A healthy supervisor can be managing an arm that is locked in cash.
* Paper limits include 2.4x gross, tier-dependent concentration, non-widening stops up to 20%, a 12% daily equity loss halt and a persistent 22% drawdown halt. These are simulation parameters. The signed BTC envelope is separate. A stop blocks new exposure on that bar. A hard halt cannot be reset by a new UTC day.
* `llm_list_usd` tracks list valuation, `llm_allowance_usd` tracks provider allowance and `llm_cost_usd` is the marginal cash deduction. Explicit provider cost takes precedence. Recognized subscription coverage without explicit cost charges no marginal cash. Other unpriced cash usage falls back to list cost when available. Subscription overhead is excluded.

## Decision memory

Each model review receives the last six completed episodes for its own trader and current regime, if available. This automatic summary includes observation times, cash percentage, outcome and return. The separate recall tool exposes notes and hypotheses as untrusted data. The episode starts before its review charge and ends at the next review before the subsequent charge. An active episode remains open until another review. A terminal hard halt or exhausted wake budget closes the episode after settlement, once at least one interval has elapsed. Open episodes are excluded from feedback. Missing, duplicate or inconsistent open-episode links stop the worker. These observations are descriptive and do not promote a strategy or change a risk limit.

## Cash and risk verification

The independent settlement calculation replays signed position changes, marks, stop crossings, funding, turnover, liquidation fees and the recorded model charge. It uses exact decimal observations from the research adapter, the same fee schedule and rational arithmetic. A difference above one billionth of a USDT on any component blocks the step. Reports expose `cash_audit_v1` per arm. Amounts are integer billionths of USDT rounded to nearest, ties away from zero. Fees and model costs are deductions. The canonical fraction carries the unrounded close forward. Rounding displayed fields separately can produce a small sum difference.

At the UTC transition the previous hour settles before the new opening snapshot. A new loss tripped on that boundary remains latched. Exact decimal comparisons enforce the daily and peak limits. Restart validates these latches and the cash balance. A checkpoint without settlement evidence cannot be resumed by this version. Archive a stopped legacy cohort intact and use a separate directory for a fresh evaluation.

## Recovery and evidence

The launcher uses `var/ai-paper-v1`. A single writer holds an advisory file lock. In `memory.sqlite`, the latest serialized arena and checksum in `paper_checkpoint_v1`, the append-only hourly report with net position transitions in `paper_steps_v1`, the corresponding checksums and previous-step links in `paper_receipts_v1`, and model memory commit together. Recovery verifies the full report history. Each new transaction verifies the current head before any model call. Missing receipts stop recovery. Preserve pre-upgrade databases separately. The worker regenerates `report.json` after a restart. An identical hour makes no new call. Before the first provider request in each forward review, the worker atomically replaces and syncs `review-v1.json` with its UTC hour. Restart compares this file with the last committed DeepSeek wake. A mismatch or unreadable intent blocks the worker, including paper protection updates. Preserve the directory and reconcile provider usage. If the outcome cannot be established, quarantine that cohort and start a separate one. Do not delete or edit the marker to resume. Older directories without a marker have no interruption evidence until their next review. Only HTTP 429 can trigger automatic model request retries. Preserve the entire directory when stopped. For a running database use SQLite's backup API. Protect local files as sensitive.

A network failure retries with bounded requests and later polling. Missing hours are processed in order for protection and funding only, with a maximum advance of 24 hours. Missing evidence, corrupt state, a conflicting configuration or a larger gap stops the worker. Investigate before restarting. Never synthesize missing bars or edit a checkpoint. The supervisor checks report age after a 20-minute startup grace period and halts on an invalid report or age over 80 minutes. Loss of the supervisor closes the worker's control pipe. A worker failure exits the supervisor for operator review.

## Remaining limitations

* Stops use hourly OHLC and modeled slippage. A gap through a stop, queue priority, latency, partial fills, mark-price funding, changes in margin tiers and real protective order acknowledgement require additional evidence. Reconciliation covers simulator state and order counts only.
* The research book retains floating-point arithmetic and exchange filter snapshots. The settlement verifier cannot recover precision already lost by the research adapter. This is insufficient for a production ledger. The AI paper policy is separate from the signed BTC guard.
* LLM calls run synchronously inside the hourly update. SQLite cannot roll back a provider charge if a process dies before commit. Check provider usage after interruption. Missing usage, a dropped response and local call traces cannot establish an exact external invoice.
* Historical replay uses archived candles, a pre-window liquidity rank, available filter snapshots and prior research knowledge. Forward ranks change. The seeded research text, expert descriptions, empirical evidence and signal narratives are hidden before 2026-12-29 17:33:33 UTC, the commit time of the original handoff and research seed. Historical expert selection, statuses and capital thresholds still reflect strategy design decisions made with later knowledge. They cannot prove out-of-sample returns. Use a fresh forward cohort.
* There is no automatic restart on persistent faults, external paging, unattended multi-month acceptance evidence, or live authorization. See [ADR 0019](adr/0019-ai-paper-isolation.md).

## Reproducing the hourly reference comparison

Use the local research archive and filter snapshot. The dates select UTC candle open dates. Each decision is timestamped at the end of its last closed hour. Historical and forward views share the same BTC trend and volatility classifier. Both test held positions against consecutive hourly bars, use the first stop crossing, and apply modeled slippage to the worse of trigger and opening price.

```sh
go run ./cmd/tetik ai-arena --start 2026-08-01 --end 2026-11-30 \
  --step-hours 1 --max-symbols 40 --dir var/close-replay-1 \
  --deepseek=false --muse=false --council=false
```

Two local runs produced byte-identical arena_report.json files for 2,928 hours. SHA-256 was `da1d19f581e51984847eaa25e4f89cf72fda9a637c3231f042b8e6fe21ecf6f6`. The filter snapshot was fetched on 2026-12-29. Input archives are local and are not distributed with the code.

| Arm | Final USDT from 100 | Maximum drawdown | Fees and slippage USDT |
| --- | ---: | ---: | ---: |
| Static | 137.6583 | 11.4460% | 21.3096 |
| Dynamic Math MoE | 114.3544 | 16.3751% | 16.1473 |

This supersedes earlier open-time labels, stop estimates and pre-mark UTC opening balances. Neither run invoked a model. These results cannot quantify the incremental value of AI or support a live promotion.
