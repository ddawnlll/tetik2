# Shadow MVP acceptance matrix

Every line names the check that decides it. A blank "Evidence" cell is an open
item, not a pass. Nothing in this file is copied from a plan or from another
worker's report; each row below was run by this verifier on
`shadow/c-gate` (merge of `shadow/integration` and `shadow/a-paper`) with
`CARGO_TARGET_DIR=/home/quant/src/tetik/var/accept/target`, a target directory
created for this verification only.

Raw outputs are in `docs/shadow/evidence/`. Money is integer micro-USDT
(1 USDT = 1_000_000); r is dimensionless; latency is milliseconds.

## P0-A — halt, resume, restart

| # | Claim | Check | Evidence |
| --- | --- | --- | --- |
| A1 | Halt prevents a new entry immediately | `console` halt hook tests | `cargo test -p console --test t33_console -- halt resume duplicate`: 5 passed. `halt_hook_runs_synchronously_before_acknowledgement` and `the_halt_hook_has_run_before_the_http_response_arrives` pass. `B_safety_gate_raw.txt` |
| A2 | An in-flight model turn cannot bypass the halt | `crates/agent/tests/gate_halt.rs` | `cargo test -p agent --test gate_halt`: 1 passed (`halt_latched_during_an_in_flight_model_turn_denies_the_entry`). The entry result contains `"error":"guard_denied","clause":"halted"`. |
| A3 | Resting entries are cancelled on halt | `agent` halt sweep test | `cargo test -p agent --test t115_halt`: 3 passed; `the_halt_sweep_cancels_resting_entries_and_keeps_protective_algos` cancels 1 resting entry and keeps the stop. |
| A4 | Resume does not clear a latched guard | `crates/console/tests/t33_console.rs` | `resume_records_the_intent_but_never_releases_the_running_latch` passes: `/api/resume` answers `halted:true`, the latch stays set, the durable record is `Resumed` for the next start. |
| A5 | Restart restores the durable brake | `agent` restore test | `t115_halt::a_restart_restores_the_halt_and_still_denies_a_new_entry` passes; the entry is denied with clause `halted`. |
| A6 | No duplicate owner event after restart | `console` duplicate owner command test | `duplicate_owner_commands_still_leave_one_durable_brake_decision` passes: 2 halts + 2 resumes leave 4 event rows and the newest decision wins. |
| A7 | Disk guard fails closed below the reserve | `deploy/disk-guard.sh` self-test | Normal run: `disk-guard: PASS`, exit 0. `TETIK_MIN_FREE_GIB=999999`: `disk-guard: FAIL`, exit 75. `A_disk_guard_raw.txt` |

## P0-B — shadow runtime

| # | Claim | Check | Evidence |
| --- | --- | --- | --- |
| B1 | Real public market feed, no keys | live shadow `state.json.feed` + run summary | `market: binance-futures-production-public`, `feed_host: fapi.binance.com / wss://fstream.binance.com`, `gaps:0`, `stale:false`; the launch command passed only the model key and console token, and the build has no signed client (B11), so no exchange key could be used. `C_live_runtime.txt` |
| B2 | 1m/5m/15m/1h/4h context | `state.json.feed.intervals` | `{"1m":128,"5m":128,"15m":128,"1h":128,"4h":128}` after the run. `C_live_runtime.txt` |
| B3 | Real model tool calls | `llm_calls > 0` and `llm_steps` rows | Live run: `llm_calls:3`, `llm_errors:0`, `tool_calls:3`; 3 `llm_steps` rows, model `deepseek-v4.1-flash`, input 5347/6495/6717 tokens, latency 975/2645/1184 ms. `C_live_runtime.txt` |
| B4 | LONG / SHORT / NO TRADE decision recorded | `state.json.last_decision` + `decisions.jsonl` | `PASS: state.json.last_decision is non-null (model deepseek-v4.1-flash, at_ms 1794786317576, text beginning "CVD collapsed 2328→86 ... Flat, no action."). decisions.jsonl holds 3 append-only lines, each with at_ms/model/text/truncated/input_tokens/cache_hit_tokens/output_tokens/latency_ms/tool_calls. 3 lines for 6 model calls because CountingLlm appends only non-empty assistant text; request_blob and response_blob stay NULL on all 6 llm_steps rows by design, and nothing was decoded from them.` `B4_C6_decision_log_e6505eb.txt` |
| B5 | Virtual balance 22 USDT | `paper` test `shadow_limits` | `cargo test -p paper`: 22 passed. `limits::tests::shadow_limits_are_the_owner_numbers` asserts `starting_balance_micro_usdt == 22_000_000`. `B_paper_ledger_llm_raw.txt` |
| B6 | Max total risk 5 USDT including costs | `paper` risk-sizing tests | 22/22 paper tests pass; `shadow_limits` asserts `max_risk_micro_usdt == 5_000_000`; `plan::tests::a_tight_stop_is_capped_by_the_risk_budget` and the preflight fee gate (`fee_to_risk 0.1825`, round-trip fee 73_000 micro-USDT) pass in all 3 scenarios. |
| B7 | Isolated, one position, max 20x | `paper` rejection tests | `shadow_limits` asserts `max_leverage == 20`; `exchange::tests::a_fill_never_flips_the_position` and `plan::tests::leverage_above_the_ceiling_is_refused` pass. |
| B8 | Maker/taker fees, slippage, funding | `paper` accounting tests | `fees_round_up`, `a_market_fill_pays_slippage_and_a_taker_fee`, `a_maker_limit_fills_only_one_tick_through`, `funding_charges_a_long_and_credits_a_short` pass. |
| B9 | STOP-FIRST in one candle | `paper` same-candle test + scenario | `exchange::tests::the_stop_wins_when_one_candle_reaches_stop_and_target` passes; the `same-candle` scenario ends `StopLoss` with 2 fills and `flat:true`. |
| B10 | Fresh-data validation fails closed | guard stale-price test | `cargo test -p guard`: all binaries pass (12 lib + 13 admission + others); `t19a_admission::a_stale_quote_blocks_a_compliant_entry` denies with clause `stale_price`. `B_safety_gate_raw.txt` |
| B11 | No signed order endpoint reachable | `scripts/check-shadow-boundary.sh` | `boundary: tetik-shadow builds without exec/signed`, exit 0; the build plan lists the `exec` artifact with an empty feature list. `A_build_boundary.txt` |

## P0-C — persistent accounting

| # | Claim | Check | Evidence |
| --- | --- | --- | --- |
| C1 | Episode id unique across restarts | `ledger` T51 test | `cargo test -p ledger --test t51_trade_record`: 8 passed, including `episode_ids_continue_across_entries_and_restarts`. `B_more_tests_raw.txt` |
| C2 | Orders and fills written from the order path | `agent` T51 test | `cargo test -p agent --test t51_episode_lifecycle`: 2 passed; `a_filled_round_trip_is_written_and_closed_by_the_order_path` passes. |
| C3 | Partial and duplicate fills are idempotent | `ledger`/`paper` tests | `t51_trade_record::partial_fills_keep_each_increment_and_add_up_to_the_position`; `paper::exchange::tests::a_duplicate_id_cannot_fill_twice`, `a_duplicate_id_stays_rejected_after_a_restore`. |
| C4 | Realized and unrealized PnL, fee accounting | `paper` tests + scenario ledgers | Scenarios: entry-tp net `pnl_micro_usd=748639` against gross `realized_pnl_micro_usdt=799900` and `fees_paid=51261`; entry-sl/same-candle `-473001` net, `-400200` gross, `72801` fees. `D_accounting_raw.txt` |
| C5 | Planned R and realized R | `paper` + episode close | Scenario episodes: r `1.871130` (entry-tp) and `-1.182207` (entry-sl, same-candle); `plan::tests::r_is_a_statistic_over_exact_integers` passes. |
| C6 | Model, provider and timestamps persisted | `llm_steps` + `decisions.jsonl` after a live run | `PASS, with a named gap: model, provider, tokens and latency are in llm_steps (6 rows, deepseek-v4.1-flash, provider "configured"); text, model and the decision timestamp are in decisions.jsonl (at_ms 1794786310067/13653/17576) and state.json.updated_ms. llm_steps itself still has no timestamp column, and session_id is NULL on all 6 rows; the join to llm_steps is by matching token counts and latency (verified for step 2: input 6569, cache 5248, output 354, latency 5174 ms on both).` `B4_C6_decision_log_e6505eb.txt` |

## P0-D — safety

| # | Claim | Check | Evidence |
| --- | --- | --- | --- |
| D1 | Entry -> TP -> close | `paper` scenario | `entry-tp` passed: `exit_kind=TakeProfit`, `flat=true`, 1 entry fill, 2 fills, `realized_pnl_micro_usdt=799900`. `C_runtime_scenarios.txt` |
| D2 | Entry -> SL -> close | `paper` scenario | `entry-sl` passed: `exit_kind=StopLoss`, `flat=true`, `realized_pnl_micro_usdt=-400200`. |
| D3 | SL and TP in the same candle | `paper` stop-first test | `same-candle` passed: `exit_kind=StopLoss`, 2 fills, `flat=true`; unit test `the_stop_wins_when_one_candle_reaches_stop_and_target`. |
| D4 | Restart with an open position | `paper` restore test | `exchange::tests::restore_keeps_an_open_position_and_resting_orders` and `fill_ids_keep_advancing_after_a_restore` pass. |
| D5 | Halt during an active model call | `gate_halt.rs` | 1/1 pass (same run as A2). |
| D6 | Stale market feed | guard + live freshness | `a_stale_quote_blocks_a_compliant_entry` passes; live state reported `stale:false` with `gaps:0`. |
| D7 | LLM timeout | `llm` t22 timeout test | `cargo test -p llm --test t22_client`: 13 passed, including `a_slow_provider_times_out_instead_of_hanging`. |
| D8 | Invalid dossier | `agent` dossier refusal test | `cargo test -p agent --test t113_wake_dossier`: 5 passed, including `a_stale_wake_dossier_is_refused_before_the_guard` and `a_partial_wake_dossier_is_refused_before_the_guard`. |
| D9 | Risk-limit violation | `guard` envelope tests | Full `cargo test -p guard` exit 0; lib 12 passed, admission 13 passed, plus management/condition/tilt binaries. |
| D10 | Ledger write failure | forced write failure on a live process | `PASS (observed): RLIMIT_FSIZE=240 KiB made the kernel refuse ledger.sqlite-wal growth (WAL stopped at exactly 245760 bytes); the process printed its normal tool/fill output and died from SIGXFSZ, exit 153. chmod 0555 mid-run did not stop ledger writes (open WAL descriptor) but did break state.json/paper-state writes.` `D10_ledger_write_failure.txt` |
| D11 | NO TRADE is a valid outcome | shadow run summary | `PASS on e6505eb: a flat run recorded three NO TRADE decisions ("Flat, no action.") in state.json and decisions.jsonl. An earlier run with a null last_decision remains recorded as unreadable, not as a pass.` `B4_C6_decision_log_e6505eb.txt` |
| D12 | Shadow cannot invoke a real order endpoint | boundary script | Same build fact as B11: `exec features:` empty. |
| D13 | Disk and memory pressure during builds | `deploy/guarded-run.sh` drill | `PASS for disk: exit 75 when free 85,639,776 KiB fell below the 89,128,960 KiB reserve; the script stopped the child and deleted nothing. Memory: unreadable: guarded-run.sh has no memory check and no memory drill exists.` `D13_guarded_run.txt` |
| D14 | A run that loses its wake source before the deadline fails closed | `tetik-shadow` supervisor test | `unit: a_run_that_stops_before_its_deadline_is_detected` passes; the feed task latches the halt hook on a terminal error and the supervisor returns before writing `summary.json`. Not fault-injected: no live feed-kill drill on this head. |
| D15 | Shadow gate proves requested-duration completion | `deploy/gate.sh` + completion predicate tests | CI covers the late-observation race: a dead child first observed after the deadline is `unproven` unless it was sampled alive at/after the deadline; only the real binary's exact-duration summary can resolve that ambiguity. No end-to-end `--shadow --minutes 2` run on this head yet. Keep open until the real gate and stale-heartbeat drills are run. |

## P1 — integration

| # | Claim | Check | Evidence |
| --- | --- | --- | --- |
| E1 | Kasa serves shadow state | `GET /api/shadow` | With bearer: HTTP 200, `available:true`, `fresh:true`, `age_ms:6284`, `feed.intervals` all 128, `stale:false`, `guard.halted:false`, `last_decision:null`. Without token and with a wrong token: HTTP 401 `{"error":"Yetkisiz istek"}`. `E_operator_http.txt` |
| E2 | Gate runner produces a PASS report | `deploy/gate.sh --shadow --minutes 3` | `PASS` on integration `e6505eb`: exit 0, `gate: PASS`, report `var/gate/20261115T234448Z-shadow-1413806/report.md`. Run table: wakes 5, tool calls 6, ledger events 5, entries after halt 0, max/p95 wake latency 13656 ms, model calls/errors 6/0, model-step p95 5174 ms, peak RSS 24 MiB, 6 samples 0 red, quick_check ok. The earlier `FAIL unreadable shadow metrics` did not recur: the gate now reads summary.json. This host also ran another worker's gate and cargo builds, which is why the wake latency is higher than the coordinator's 3443 ms. `E2_gate_e6505eb.txt`, `E2_gate_e6505eb_report.md` |
| E3 | Shadow systemd unit | `systemd-analyze verify` | `PASS: a copy with only host paths changed (ExecStart=.../target/debug/tetik-shadow, real working dir, test env file) verifies with EXIT=0 and no output. The shipped unit exits 1 only with "Command /opt/tetik/bin/tetik-shadow is not executable", i.e. the binary is not installed here, not a unit error.` `E3_unit_verify.md` |
| E4 | Ledger integrity after a run | `PRAGMA quick_check` | `ok` for all three scenario ledgers and for the gate run ledger. `D_accounting_raw.txt`, `E_gate_report.md` |

## Runs that failed outside a row

- `cargo test -p ledger --all-features`: 19 passed, 1 failed.
  `tests::append_100k_events_within_budget` took 3354 ms against a 3000 ms bound
  while three test builds and a property test were running. It is a timing
  budget failure, not an accounting mismatch; the failure is recorded here, not
  hidden by a re-run. `B_paper_ledger_llm_raw.txt`
  Re-run alone on `e6505eb`:
  `cargo test -p ledger --all-features --lib tests::append_100k_events_within_budget -- --exact --nocapture`
  -> `100k bulk append: 1933 ms (bound 3000 ms)`, `1 passed`, exit 0 (an earlier
  isolated run on 474c93c measured 1997 ms). The bound holds when the machine is
  not building; the original failure stays recorded as a load-sensitivity data
  point. `ledger_budget_alone.txt`
