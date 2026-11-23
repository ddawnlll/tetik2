# Tetik status — 2026-11-16

This file records the resumable state of the running system. It is not a card
and it is not acceptance evidence; the cards in `docs/TASKS.md` keep that.

## Merged in this batch

| PR | What | Merge commit |
| --- | --- | --- |
| #141 | Shadow gate proves the requested runtime completion | `cde650a` |
| #145 | V01 five-minute market archiver | `64c0715` |
| #148 | V01U archive systemd unit and runbook | `79d0341` |
| #147 | V02 historical kline and funding dataset | `5ae11d5` |
| #149 | V03 UTC days, event labels, base rate | `d2171cc` |
| #150 | V04 dataset/study operator runbook | `7b29945` |
| #146 | Console rejects future shadow state timestamps | `aa62c02` |
| #151 | V02F base volume at a 1e4 scale | `1fd2d24` |
| #152 | Status snapshot after the V01-V04 batch | `5c2fa07` |
| #154 | V05-V08 radar, opportunity book and deepseek desk | `7fd2c09` |
| #156 | Volume-scale fix, flash-only desk, negative out-of-sample evidence | `7d6d7bb` |

## Running on this host

No systemd install is available here (no passwordless sudo, `/opt/tetik` does
not exist), so both collectors run as detached user processes under the
checkout. The units in `deploy/systemd/` remain the supported deployment path.

| Process | Data | Log | Started |
| --- | --- | --- | --- |
| `tetik-archive collect` | `var/archive/market.sqlite` | `var/accept/archive-collector.log` | 2026-11-16 21:35 UTC |
| `tetik-dataset sync --no-funding` | `var/dataset/market.sqlite` | `var/accept/dataset-backfill2.log` | 2026-11-16 22:19 UTC |

The archive writes one 150-symbol cell every five minutes; every failed datum
is a named `missing` row. The backfill is the 24-month USDT kline pass, roughly
7,000 archives; it skips recorded months, so a restart resumes. Funding is a
second pass over the same months and has not been started.

## Resume after a restart

```sh
cd /home/quant/src/tetik
nice -n 10 ionice -c3 target/debug/tetik-archive collect >>var/accept/archive-collector.log 2>&1 &
nice -n 10 ionice -c3 target/debug/tetik-dataset sync --no-funding >>var/accept/dataset-backfill2.log 2>&1 &
# after the kline pass completes:
target/debug/tetik-dataset sync          # funding for the same months
target/debug/tetik-dataset report --dataset funding
```

Then derive the study tables and check the denominator:

```sh
target/debug/tetik-dataset report --from 2024-11 --to 2026-10
target/debug/tetik-dataset aggregate
target/debug/tetik-dataset label
target/debug/tetik-dataset baserate --json
```

## Verified, and what is not

- V01-V04 and V02F: unit tests, clippy and the real-bucket smokes recorded under
  their cards. The 24-hour archive completeness report and the 24-month dataset
  backfill are operational runs, not CI.
- The 48-hour demo gate (D15) is still open: it needs `OPENCODE_GO_API_KEY` and
  `KASA_TOKEN`, and the real two-minute shadow run.
- `tetik-core`'s real `--hours` gate still reports several metrics as
  `unreadable` until the core persists its run report.

## Next actionable work

1. **V05 baseline rule** (roadmap step 4): relative strength + volume increase +
   4h breakout on the V03 tables, measured against the base rate after a
   configured cost. Needs no owner decision; deny it if the effect is absent.
2. **COND-127D**: revenge-zone labelling and the fills fallback for the losing
   streak, the two items COND-127C left.
3. **Archive gap healing**: a missed five-minute cell stays `never_attempted`
   forever; a bounded backfill of the last N cells would close the hole after a
   restart.

## Blocked on the owner

- #110 crash stop and the maintenance-margin distance (ADR 0007/0010).
- #114 late-chase entries (ADR 0008).
- #122 profit-locking trailing stop refused as `stop_beyond_crash` (ADR 0009).
- Any change to `config/envelope.toml`, `crates/guard` denial paths or
  `tests/safety/`.

## 2.0 radar batch — 2026-11-17

The 2.0 discovery layer is implemented as an additive crate, `radar`, with the
`tetik-radar` binary. It does not import `guard`, `ledger` or `exec`, does not
sign a request, and does not change `config/envelope.toml`, `crates/guard` or
`tests/safety/`.

Shipped in this batch:

- V05 baseline: four-hour breakout + volume + relative strength, net of 14 bps,
  measured against the unconditional base rate.
- V06 radar: integer features, five-axis score, movement kind and phase, durable
  candidate lifecycle with TTL/promotion/dedup, historical scan and public live
  scan.
- V07 opportunity book: early move, trend rider and post-pump reversal plans;
  limit entries at the retest; one risk budget with concurrent, daily-loss,
  cooldown and loss-streak rules; a 127-day replay.
- V08 desk: Chief and Skeptic on `deepseek-v4.1-flash`, advisory only, replies
  validated against a JSON schema and stored with an estimated cost.

Current evidence (2026-11-17) uses the frozen snapshot
`var/radar/frozen-20261117.sqlite` (8.2 GB, `sqlite3 .backup`, copied at
2026-11-17T01:52Z). Earlier in-sample runs happened while the dataset was still
backfilling and produced +20.76R and +35.92R at different times. Those numbers
are not reproducible and are not evidence; only the frozen-snapshot numbers
below are.

| Measure | In sample | Out of sample 1 | Out of sample 2 |
| --- | --- | --- | --- |
| Window | 2026-06-15..2026-10-20 | 2026-01-01..2026-05-31 | 2025-11-01..2025-12-31 |
| Symbols / step | 150 / 1h | 150 / 1h | 150 / 1h |
| Symbol-hours scanned | 446,931 | 500,212 | 210,215 |
| Candidates / ready / alerts | 17,708 / 10,125 / 1,918 | 16,051 / 9,543 / 1,941 | 9,285 / 5,517 / 741 |
| Paper trades | 846 | 976 | 373 |
| Wins / losses / win rate | 341 / 505 / 40.30% | 357 / 619 / 36.57% | 129 / 244 / 34.58% |
| Net R (5 USDT unit) | +37.27R | -27.73R | -17.70R |
| Profit factor | 1.10 | 0.93 | 0.90 |
| Max drawdown | 9.47% | 25.41% | 11.43% |
| Final equity | 1,186.37 USDT | 861.32 USDT | 911.46 USDT |
| V05 baseline edge | +4 bps, -4 pp | -20 bps, 0 pp | -7 bps, -1 pp |

The in-sample gain did not survive either out-of-sample window. The frozen
snapshot removes dataset drift from the comparison; it does not change the
conclusion. This is a shadow research result with no funding cost in the
historical data; no playbook is promoted and no capital is allocated.

The kline backfill completed at 2026-11-17T02:49Z: 14,152 symbol-months,
121,601,578 five-minute candles, 897 symbols, 2024-11..2026-10, zero failures,
9.6 GB. The funding table is still empty because the sync ran with
`--no-funding`. The frozen snapshot was taken at 01:52Z, before the last
symbols finished; it remains the evidence source, while the live dataset is
now larger.

Background processes:

| Process | Data | Log |
| --- | --- | --- |
| `tetik-archive collect` | `var/archive/market.sqlite` | `var/accept/archive-collector.log` |
| `tetik-radar live --loop-secs 900 --desk` | `var/radar/radar.sqlite` | `var/accept/radar-live.log` |
| `tetik-radar live --paper` (opt-in) | `var/radar/paper.sqlite` | `var/radar/paper-health.json` |

Not done yet:

- The funding pass over the historical dataset, and funding cost in replay.
- Forward validation of the paper book over a fixed window; the book is
  restart-safe but the strategy still has no proven edge.
- Promotion of any playbook; the desk remains advisory and the live paper book
  is shadow-only.
- The X inbox works: twscrape 0.21 wrote five posts on 2026-11-18 and
  `tetik-cli x-inbox` archived them. `live --news-inbox` flags exact ticker
  mentions from the last 24 hours; it does not infer symbols from prose.

## Execution bridge — 2026-11-17

`bins/tetik-radar-exec` is the first path from a radar plan to the guarded
order layer. It is dry-run by default and writes each approved plan to
`var/radar/execution-intents.jsonl`. `--execute` requires
`TETIK_RADAR_EXECUTE=1`, a `demo` runtime and a desk `enter`; it places through
`GuardedHost`, installs the plan stop/target, and closes on the plan hold
window. The live guard source and the multi-symbol envelope remain blocked on
[ADR 0012](adr/0012-question-live-radar-execution.md), so the bridge is
BTCUSDT-only and cannot spend real money.

A dry run on 2026-11-17 scanned the live universe with `--top 30` and found no
ready BTCUSDT plan, which is expected while BTC is not the opportunity. The
guarded entry path itself is covered by a `SimExchange` test in the binary.
