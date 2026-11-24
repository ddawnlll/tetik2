# Radar 2.0 runbook

The radar is the 2.0 discovery and opportunity layer. The `radar` crate is
**shadow-only**: it reads public market data and the V01/V02 archives, writes
candidates, plans and paper trades under `var/radar/`, and never signs an
exchange request. It does not import `guard`, `ledger` or `exec`, and it does
not change `config/envelope.toml`, `crates/guard` or `tests/safety/`.

The separate `tetik-radar-exec` bridge is the only path from a radar plan to
the guarded order layer. It is demo-only and BTCUSDT-only until the owner
answers [ADR 0012](adr/0012-question-live-radar-execution.md).

## Pieces

| Piece | Where | What |
| --- | --- | --- |
| Features | `crates/radar/src/features.rs` | 5m bars to integer returns, ATR, volume ratio, 4h breakout, taker share, funding/OI context |
| Score | `crates/radar/src/score.rs` | five axes and the `watching`/`ready` gate |
| Classification | `crates/radar/src/classification.rs` | movement kind and phase |
| Lifecycle | `crates/radar/src/store.rs` | one active row per symbol, TTL, promotion, events, decisions |
| Live scan | `crates/radar/src/live.rs` | public ticker ranking, then klines for the top symbols |
| Plans | `crates/radar/src/plan.rs` | early move, trend rider, post-pump reversal; limit entries and net R |
| Paper book | `crates/radar/src/book.rs` | one risk budget, concurrent cap, daily halt, cooldown, loss-streak halving |
| Replay | `crates/radar/src/replay.rs` | scanner and book on the V02 dataset, plus the V05 baseline |
| Desk | `crates/radar/src/desk.rs` | Chief and Skeptic on `deepseek-v4.1-flash`, advisory only |

## Commands

```sh
# Historical candidate snapshot at one UTC time.
target/release/tetik-radar scan --at 2026-10-01 --symbols 150 --top 20

# V05 baseline on the same window as a replay.
target/release/tetik-radar baseline --from 2026-06-15 --to 2026-10-20 --symbols 150

# Full replay: scanner, plans, paper book, and the baseline in one report.
target/release/tetik-radar replay --from 2026-06-15 --to 2026-10-20 --symbols 150

# One live public scan. Add --desk for the two model calls per ready candidate.
target/release/tetik-radar live --once --top 100 --desk --json

# Continuous live scan, every fifteen minutes.
setsid nohup target/release/tetik-radar live --loop-secs 900 --top 100 --desk \
  > var/accept/radar-live.log 2>&1 &

# What the store remembers.
target/release/tetik-radar report
```

Reports are written to `var/radar/replay-*.json`, `var/radar/baseline-latest.json`
and `var/radar/live-latest.json`; the live scan also appends one JSON line per
scan to `var/radar/live.jsonl`.

## Data reality

- The V02 dataset contains 5m candles only: 14,152 symbol-months,
  121,601,578 rows, 897 symbols, 2024-11..2026-10, zero failures after the
  backfill completed on 2026-11-17. Everything above five minutes is
  aggregated in memory.
- The historical funding table is empty because the backfill ran with
  `--no-funding`. Historical plans therefore have no funding cost, and the
  squeeze classifier and short playbook cannot fire in replay.
- The V01 archive started on 2026-11-16 and supplies funding, open interest and
  taker flow to the live scan only.
- The live scan reads the public `fapi.binance.com` endpoints. It does not use
  the demo environment and does not need an API key.

## Frozen snapshot

Replays are only comparable when they read the same dataset. The live dataset
is still backfilling, so freeze it before an evaluation:

```sh
sqlite3 -cmd ".timeout 60000" var/dataset/market.sqlite \
  ".backup var/radar/frozen-20261117.sqlite"
target/release/tetik-radar replay \
  --dataset var/radar/frozen-20261117.sqlite \
  --from 2026-06-15 --to 2026-10-20 --symbols 150 --step-hours 1
```

`var/radar/frozen-20261117.sqlite` (8.2 GB) is the snapshot used for the
numbers below. The dataset was still backfilling when the earlier +20.76R and
-17.41R runs happened; a rerun against the still-changing database gave
+35.92R in sample. Those earlier numbers are not evidence. Use the frozen
snapshot.

## What the current evidence says

All three windows use 150 symbols, one-hour decisions and five-minute bars
from the frozen snapshot:

| | In sample | Out of sample 1 | Out of sample 2 |
| --- | --- | --- | --- |
| Window | 2026-06-15..2026-10-20 | 2026-01-01..2026-05-31 | 2025-11-01..2025-12-31 |
| Scanned | 446,931 | 500,212 | 210,215 |
| Candidates / ready / alerts | 17,708 / 10,125 / 1,918 | 16,051 / 9,543 / 1,941 | 9,285 / 5,517 / 741 |
| Trades (win rate) | 846 (40.30%) | 976 (36.57%) | 373 (34.58%) |
| Net R | +37.27R | -27.73R | -17.70R |
| PF / maxDD | 1.10 / 9.47% | 0.93 / 25.41% | 0.90 / 11.43% |
| Final equity | 1,186.37 | 861.32 | 911.46 |
| V05 edge | +4 bps | -20 bps | -7 bps |

Reading:

- The in-sample gain did not survive either out-of-sample window. The edge is
  not proven and the in-sample number should be treated as overfit.
- The V05 baseline is negative in both out-of-sample windows, so the issue is
  not only the playbook: this market sample did not reward the simple breakout
  premise.
- Funding is missing from the historical data. Any multi-hour trade must pay it,
  and the next evaluation must include it before this layer is trusted.
- The out-of-sample losses are the stronger signal: do not promote.
- Promotion requires funding costs and a positive net result after them; a
  frozen snapshot and a third window are now in place.

## Execution bridge (demo only)

`bins/tetik-radar-exec` scans, asks the desk, and writes every approved plan to
`var/radar/execution-intents.jsonl`. By default it sends nothing.

```sh
# Dry run: scan, ask the desk, write intents.
target/release/tetik-radar-exec --once --top 20

# Demo execution: requires TETIK_RADAR_EXECUTE=1 and env = "demo".
TETIK_RADAR_EXECUTE=1 target/release/tetik-radar-exec --loop-secs 300 --top 20 --execute
```

The bridge refuses `env = "live"`, refuses a plan whose symbol is not the
envelope symbol, converts the plan to the guard's fixed BTC units, requires a
desk `enter`, and keeps one position. After a fill it installs the plan stop
and target; after the plan hold window it cancels the protective pair and
sends a reduce-only market close. `var/radar/execution-active.json` survives a
restart so the position is re-protected. The guard source is the demo source,
so this is not a real-money path.

## Live paper book

`live --paper` runs a restart-safe paper book against the public five-minute
candles. It is the only live fill path and it never signs an order.

```sh
target/release/tetik-radar live --loop-secs 900 --top 100 --paper \
  --paper-db var/radar/paper.sqlite --paper-equity 1000 \
  --paper-risk-ppm 2500 --paper-max-concurrent 2 --paper-max-same-side 1
```

State lives in `var/radar/paper.sqlite`: `paper_positions`, `paper_orders` and
`paper_state`. On restart the book reloads open positions and pending orders
and recomputes realized equity from closed rows, so a crash between a close and
a state write cannot lose PnL.

Every cycle:

1. Marks open positions against closed five-minute bars and applies the stop,
   target or time stop. A gap fills at the bar open, not at the level.
2. Fills or expires pending limit entries; a daily halt or the kill switch
   cancels them instead.
3. Refuses new entries when the scan is older than `stale_ms`, the daily loss
   halt is active, `TETIK_RADAR_NO_NEW` is set, or the risk caps are full.

A market entry fills at the current ticker price, not at the better of the plan
price and the ticker, and is re-sized at that fill so a worse price cannot spend
more than the risk budget. A fill already past the target, or on the wrong side
of the structural stop, is refused, as in replay. A fill below the exchange
minimum notional is refused. A limit order is checked against the bars inside
its life before it is cancelled, and its fill and position insert are one
transaction. The book holds a single-writer lock next to the database, so a
second live loop fails instead of sharing the state.

The live paper book does not implement the optional partial exit; a TrendRider
plan runs to its stop or target. Replay applies the 1.5R partial, so live and
replay TrendRider results are not directly comparable.

Health is written to `var/radar/paper-health.json` after each cycle. A non-empty
`errors` array means at least one symbol could not be marked; the book skips
that symbol instead of acting on stale bars. `live-latest.json` carries the same
report under `paper`. The live scan refuses symbol bars older than ten minutes
and archived funding, taker or open-interest context older than ten minutes.
The daily loss halt is sticky for the UTC day: a later win does not re-enable
entries, and its resting orders are cancelled when it trips.

Default risk is 0.25 percent of the paper equity, at most two positions, at most
one per side, with a two percent daily loss halt. The paper book does not charge
historical funding: the funding table is still empty. It is a forward
validation tool, not a profit claim.

## Profitability experiments

The first attempt to make the book profitable was to cut givebacks. A
breakeven stop after 0.5R changed the frozen-snapshot results to:

| Window | Baseline | Breakeven 0.5R |
| --- | --- | --- |
| 2025-11..12 | -17.70R | +1.98R |
| 2026-01..05 | -27.73R | -2.46R |
| 2026-06..10 | +37.27R | -6.58R |

It reduces losses out of sample and destroys the trend-following profit in
sample. A filter requiring ETH and SOL above their 16.7-hour moving average
turned all three positive (+3.32R, +1.55R, +9.21R), but the 24-hour version
flips the first out-of-sample window negative. That is a window choice, not an
edge.

Allowing unfunded short breakdowns made the 2025-11..12 window worse (-22.07R
against -17.70R). A weekly cross-sectional momentum and reversal screen over
all 897 symbols was also unstable: the 7-day reversal worked in one window and
failed in the other two, while 28-day momentum worked only in the first
out-of-sample window after costs. Nothing survived the three windows, so none
of these settings is enabled by default. The `--breakeven-r` and
`--unfunded-shorts` flags exist only for this research and must not be treated
as promoted settings.

## Desk

The desk sends one ready candidate to the Chief and then to the Skeptic. Both
calls use the model assigned to the `trader` role in `config/models.toml`, which
is `deepseek-v4.1-flash` on the `opencode-go` provider. The API key comes only
from `OPENCODE_GO_API_KEY`; a missing key fails closed. The reply schema lives
in `prompts/schemas/radar_verdict.json`; the prompts are in `prompts/radar/`.

The desk is advisory. A `skip` or a Skeptic `veto` is recorded, never executed.
The deterministic plan and paper book remain the only path to a simulated fill.

## External sources

The X ingest sidecar is installed in `.venv-x` and the session keys are read
from the environment, never printed. The 2026-11-17 attempts failed inside
twscrape 0.17 with `IndexError: list index out of range` and locked the account
for fifteen minutes; no rows were written. On 2026-11-18 the sidecar was moved
to twscrape 0.21.0 and adapted to its `AccountsPool` and media models. One
`--once --limit 5` poll then wrote five posts, and `tetik-cli x-inbox` archived
all five in `var/ledger.sqlite`. Do not run the old client and do not retry in a
loop; a failed attempt can lock the account again.

`live --news-inbox var/x-inbox` reads the same NDJSON and sets
`MarketContext.news_flag` for a ticker only when a post from the last 24 hours
contains its exact base ticker (`AVAX`) or cashtag (`$AVAX`), or a short alias
(`AVALANCHE`). The flag adds ten score points; it never executes a trade. The
`tetik-radar-exec` bridge enables this inbox by default.

## Safety checks

- `target/release/tetik-radar` has no `exec` dependency and no signing code.
- New tables live in `var/radar/radar.sqlite`; the ledger is separate.
- Replay opens at most three paper positions; the live paper book opens at most
  two. Live mode writes candidates, plans, decisions and paper fills. No live
  order path exists.
- Never put `X_AUTH_TOKEN`, `X_CT_0` or `OPENCODE_GO_API_KEY` in a prompt, a
  log line, a report or a commit.
