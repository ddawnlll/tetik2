# Go cutover checklist

**Status: offline and paper only. Do not replace the Rust process.** Parity with `ddawnlll/tetik` (`main` `5a54282`) is **not** complete. No demo or production trading credentials are required for the offline checks. Rust acceptance evidence does not count as acceptance of this binary.

## Crate-by-crate parity table

Reference: `ddawnlll/tetik` (`main` `5a54282`, 22 workspace crates). Golden fixtures are generated reproducibly by `ddawnlll/tetik` branch `goldens/g00-generator` (`0e1cb70`) and checked in under `testdata/rust/` (PR #3).

| Rust crate | Go package(s) | Status | Golden fixture / proof |
| --- | --- | --- | --- |
| `core` | `internal/core`, `internal/fixed`, `internal/replay` | ported | `testdata/rust/core_money.json`, `testdata/rust/canonical_json.json` |
| `config` | `internal/config`, `internal/operator` | partial | `testdata/rust/config_cases.json` (envelope + cross-file policy bounds) + `[fees]` (`maker_bps`, `taker_bps`, defaults `2`/`5` bps) from `config/tetik.toml`; full typed schemas for all 6 files absent |
| `guard` | `internal/guard` | ported | `testdata/rust/guard_verdicts.json` (9 allow + all 37 admission/check/policy deny clauses), `testdata/rust/refusals.json` (tilt, revenge, exact condition parity after `ddawnlll/tetik#187`, ledger-backed entry gate `condition_bad`/`condition_unavailable`/`tilt_cooldown`/`condition_medium_qty_too_small`, config-fed default + non-default `4`/`8` bps fee gate) |
| `ledger` | `internal/ledger` | ported | None yet (verified against read-only reference SQLite schema `0005` backup) |
| `replay` | `internal/replay` | ported | `testdata/rust/replay/day1/` + `testdata/rust/replay/day1_report.json` (hash, 5 events, 5 decisions, 4 fills, net `-367`) |
| `archive` | `internal/marketdata` | ported | None yet (verified against read-only reference archive backup: 1,900 cycles, 235 symbols) |
| `dataset` | `internal/marketdata` | ported | None yet (Go unit tests only) |
| `prompts` | `prompts/`, `internal/operator` | ported | None yet (`prompts-check`: 29 files, 17 templates, 8 schemas) |
| `feed` | `internal/runtime` | partial | None yet (public BTCUSDT candles; full multi-stream/depth/liquidation parity absent) |
| `signals` | `internal/signals` | partial | None yet (absent: per-trade order flow, CVD divergence, liquidations, order blocks) |
| `paper` | `internal/runtime` | partial | None yet (isolated `shadow --paper-tools`; separate checkpoint format) |
| `radar` | `internal/radar` | partial | None yet (public scan/score/replay/paper present; **radar execution absent**) |
| `llm` | `internal/llm` | partial | None yet (bounded HTTP transport + budget accounting only) |
| `exec` | `internal/execution`, `internal/protection`, `internal/binance`, `internal/runtime` | partial | None yet (`core --demo-entry` against a local fake exchange only; never run on the demo exchange, live disabled) |
| `console` | `internal/operator` | partial | None yet (read-only panels + paper controls; **full Kasa absent**) |
| `learn` | `internal/learning` | partial | None yet (read-only recall + manual paper create/reinforce; **reviewer automation absent**) |
| `memory` | `internal/runtime` | partial | None yet (bounded lesson recall only; full memory/compaction absent) |
| `agent` | none | absent | Explicit failing `TestRustGoldenAbsentRefusals` (`agent/src/tools` refusals + `chased_entry`; **agent Trader loop wired to the desk absent**; condition/tilt entry gate moved to ported in `internal/guard`) |
| `desk` | none | absent | None (multi-analyst desk orchestration absent) |
| `sources` | none | absent | None (external source ingestion/classification/extraction absent) |
| `chart` | none | absent | None (chart renderer not ported) |
| `sandbox` | none | absent | None (`run_python` sandbox not ported) |

**Absent today:**
- Agent Trader loop wired to the desk
- Reviewer automation
- Radar execution
- Full Kasa
- Production watchdog ownership
- Demo entry by the Trader (`core --demo-entry` takes the order from the owner only)

## Measured build and test numbers

Measured on **2026-11-24** on the named host: **6-core Intel(R) Xeon(R) CPU E5-2680 v2 @ 2.80GHz, 11 GiB RAM, Linux 6.12.115+deb13.1-amd64 (oVirt RHEL VPS)**, `go1.27.3 linux/amd64`.

| Metric | Go (`tetik2`) | Rust baseline (`tetik`) |
| --- | --- | --- |
| Cold build (`CGO_ENABLED=0 go build -trimpath -o bin/tetik ./cmd/tetik`, empty `GOCACHE`) | **98.39s** (`1m38s`) | **3m12s** (clean build on 6-core, 11 GiB VPS) |
| Warm build (`CGO_ENABLED=0 go build -trimpath -o bin/tetik ./cmd/tetik`) | **0.75s** | n/a |
| `GOCACHE` size (after cold build / host default with test+race cache) | **169 MiB** / **1.7 GiB** | n/a |
| Single static binary size (`bin/tetik`) | **20,358,948 bytes (19.4 MiB)** | n/a |
| Test time (`go test -count=1 ./...`) | **8.30s** | n/a |
| Race test time (`go test -race -count=1 ./...`) | **39.44s** | n/a |

## Offline rehearsal

1. `go test -count=1 ./...`, `go test -race -count=1 ./...`, and `go vet ./...` must pass.
2. Build with `CGO_ENABLED=0 go build -trimpath -o bin/tetik ./cmd/tetik`. Run `doctor --config-only`, `prompts-check`, and `shadow --scenario same-candle`. The last command must show zero signed endpoints, two paper fills, and no open position.
3. Use copies of the reference ledger, an archive, and a Zstandard recording, never writable shared files. Compare replay hash, counts, net outcome, migrated schema, and coverage against the Rust fixtures.
4. `core` and `watchdog` without demo flags must reject. `watchdog --demo`, `core --demo-entry`, `core --demo-reconcile`, `core --demo-protect` and `core --demo-clear` must reject `BINANCE_ENV=live`. `core --demo-halt` uses no credentials and sends nothing. `radar-exec --execute` must reject before touching state.
5. Exercise local HTTP fixture failure cases: ambiguous maker POST without resend, wrong-side/stale/missing data, mismatched fills and position with unchanged cursor, lock contention, halt followed by resume in the same process, and independent stop installation before cancellation.

## Before signed demo acceptance

- Review the demo supervisor (`core --demo-entry`, `docs/adr/0015-one-demo-entry-path.md`). It must use authoritative permissions, isolated one-way mode, leverage and margin/account evidence, verifiable opening balance and strict market freshness at dispatch, and block on ambiguity even across crashes. Never adopt an unknown order or infer a confirmed flat state from a missing response.
- `doctor --demo-risk` independently reconstructs UTC opening equity using read-only signed demo requests. It rejects incomplete history, unsupported precision, changing account evidence and unprovable midnight positions. It neither writes a baseline nor authorizes entry.
- On a dedicated flat demo account, verify instrument filters, the exact post-only response, partial and asynchronous fills, protection installation, cancellation/close responses, duplicate fills, reconnect, and ambiguous write recovery. Verify that conditional-order child fills can be linked to their reduce-only orders. Do not run these write tests against the production URL.
- Rehearse an independent watchdog takeover with a killed core and stale heartbeat, including network timeouts, persistence errors, an exchange stop rejection and emergency close. A loopback fixture or `doctor` output is not exchange acceptance.

## Before production acceptance

- Compare the complete Trader tool and dossier behavior, memory/reviewer workflows, operational APIs, directives, data and report formats, and production watchdog ownership with the reference. The Go paper dossier includes confirmed swings, unfilled five-minute gaps, merged liquidity pools with one-close sweeps, a 15-minute volume profile, candle-body CVD, settled funding, and five-minute open-interest changes when available. True per-trade order flow, CVD divergence, liquidations, and order blocks are absent. Owner-reviewed lesson evidence and bounded prompt recall are supported for isolated paper, but reviewer automation is not. Full Kasa parity and radar execution remain absent.
- Review the owner risk envelope and every venue write with the owner. Do not add production routes as a side effect of enabling demo. Document exclusive ownership, the deployment artifact and configuration, the runbook for outages, and a rehearsed rollback using a verified backup.
- Obtain explicit operator sign-off for a separate cutover. Require zero unmanaged positions and orders, one writer per account, confirmed exchange-side protection, monitored alarms, and a rollback that never opens exposure or cancels the only protective stop. Keep the legacy service available for the approved rollback, never acting concurrently on the same account.
