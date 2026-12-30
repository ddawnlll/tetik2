# Experiment 004 - Edge research on real history (Phase 2)

Status: APPROVED -- the owner accepted all seven proposed answers (2026-12-22). No
code, no data download and no result exists yet.

Learning rule: **R3**, chosen by the owner on 2026-12-22 from experiment 003.
R3 stays a lab rule in this experiment. The production lesson path is unchanged.

## Question

On 1h and 4h bars of BTCUSDT and large-cap altcoins, does any pre-registered
condition separate good trades from bad ones for the two mechanical setups,
strongly enough to survive R3 and then one untouched year?

"No" is a valid result. Legacy radar was negative out of sample, and no edge is
assumed here.

## What changes from Phase 1

Phase 1 used independent synthetic trades. Real history breaks three of its
assumptions. The figures below come from a planning simulation (4,000 null runs
per row, trade NetR standard deviation 1.3R); Stage B measures them again on the
real dataset.

**1. Trades on the same day are not independent.** Large caps move together, and
a condition such as "range regime" covers a whole day. With no real effect, a
nominal 5% test on single trades gives:

| same-day outcome correlation | per trade | per day (collapsed) | per trade, after the shuffle in the 001c plan |
| --- | --- | --- | --- |
| 0.0 | 4.7% | 4.9% | 5.0% |
| 0.2 | 10.6% | 4.7% | 4.8% |
| 0.4 | 15.5% | 4.8% | 4.7% |

The last column matters: shuffling single outcomes, as 001c describes, destroys
the correlation and would report a broken test as healthy. Stage B uses a
rotation instead.

**2. 250 items are too few.** Experiment 003 reported 23% detection for R3 at
k=0.25, but half of the 6,000 candidates in that family had a real effect, which
makes Benjamini-Hochberg lenient. With 72 candidates of which 4 are real:

| evidence items | lift 0.25R | lift 0.35R | lift 0.50R |
| --- | --- | --- | --- |
| 250 | 2% | 8% | 27% |
| 400 | 6% | 21% | 54% |
| 1,000 | 28% | 70% | 98% |
| 1,700 | 58% | 93% | 100% |

(20% of items in condition, out-of-condition mean -0.10R, 300 runs per cell.)

**3. The lab evaluator would look only at the oldest data.** `evaluateCandidate`
truncates a stream at 400 items and decides at 250 to 400. On six years of
history that is the earliest part of the sample. It also decides at item 400
when the 50 in / 200 out minimum is not met.

R3 is therefore applied to **all discovery items, once**. It remains a
fixed-sample, single-look rule. Only the sample size changes.

## Data

- **Source**: the existing `tetik dataset sync` (Binance public archive), 5m
  klines and funding. 1h, 4h and 1d bars are aggregated from 5m, so signals and
  fills cannot disagree. An incomplete aggregate bar produces no signal.
- **Universe**: BTCUSDT plus the 19 USDT perpetuals with the highest median daily
  quote volume over the trailing 180 days. Re-picked each quarter using only
  earlier data; an altcoin needs 180 days of history, of which the archive may
  miss at most five; stablecoin bases and commodity, stock and index contracts
  are excluded. Later-delisted symbols stay in. Volume stands in for market cap,
  which the archive does not contain.
- **Splits** by `decision_ms`, UTC:

| split | range | use |
| --- | --- | --- |
| warm-up | 2020-01-01 to 2020-03-31 | indicator history only, no signals |
| discovery | 2020-04-01 to 2025-11-30 (2,070 days) | Stages B and C |
| embargo | the last 4 days of discovery | dropped, because trades could close in the holdout |
| holdout | 2025-12-01 to 2026-11-30 (365 days) | Stage D, once |

  Altcoins enter once they meet the 180-day rule, so 2020 has few symbols. The holdout is not perfectly clean: field lessons from November
  2026 already shaped the legacy setup rules.

- **Integers**: `internal/signals` uses 0.10-USDT ticks and an equal-level
  tolerance of 5 ticks, which is meaningful only for BTC. The lab detectors work
  on e8 prices with ATR-relative tolerances and do not touch `core.Price`,
  `core.Qty` or `internal/signals`.

The schema is [`004-schema.sql`](004-schema.sql).

## Setups

Both follow the definitions in `docs/legacy/DESIGN.md`, on one setup timeframe
(1h with 4h bias, 4h with 1d bias). `ny_london_sweep` is excluded because it
needs 5m and 15m triggers.

| | `sweep_reversal` | `target_first_fvg` |
| --- | --- | --- |
| Context | discount for long, premium for short | same |
| Trigger | equal lows/highs swept with a close back inside, then a body-close CHoCH and an FVG, all within 12 bars | displacement bar that leaves an FVG |
| Entry | limit at the FVG midpoint, valid 12 bars | same |
| Stop | beyond the sweep wick | beyond the swing that created the FVG |
| Target | nearest opposite unswept pool | same |

Fixed parameters: swing N=3, confirmed 3 bars later; equal levels within
0.1 x ATR(14); displacement body at least 1.5 x ATR with the close in the outer
25% of the bar; stop buffer 0.05 x ATR; stop distance at least 1.2 x ATR(15m).

A signal is stored as `rejected`, with its reason, when planned reward is below
1R or round-trip fees exceed 20% of 1R (`max_fee_to_risk`). A signal that arrives
while a trade of the same symbol, setup and timeframe is open gets the outcome
`overlap` in the settle step and is not counted.

## Fills and costs

Pessimistic whenever a 5m bar is ambiguous.

- Entry fills only if price trades at least 1 bp **through** the limit. A touch
  is not a fill.
- If stop and target fall in the same bar, the stop wins. On the fill bar only
  the stop can trigger.
- A gap through the stop exits at the bar open.
- Time exit after 24 setup bars (24 hours on 1h, 4 days on 4h).
- Fees from `config/tetik.toml`: maker 2 bps for entry and target, taker 5 bps
  for stop and time exits.
- Slippage on taker exits: 2 bps for BTC, 5 bps for others. This is an
  assumption, not a measurement. Results are also reported at double slippage.
- Funding is the actual rate at every settlement inside the trade.
- No partial exits and no breakeven move. The radar `walkForward` is not reused:
  it applies a partial fill before checking the stop in the same bar, which is
  optimistic.

`net_r = gross - fees - slippage - funding`, in units of initial risk. It does
not depend on size or leverage, so the agent's sizing freedom is untouched.

## Candidates

Nine conditions, all known at the close of the signal bar:

| id | in condition when |
| --- | --- |
| `htf_aligned` | the last confirmed structure break on the bias timeframe points to the trade side |
| `regime_range` | the legacy range definition holds on the setup timeframe |
| `regime_trend` | the legacy trend definition holds |
| `band_edge` | entry is in the outer 20% of the current band, on the favourable side |
| `ny_ldn_hours` | the signal closes between 03:00 and 16:00 New York time |
| `vol_high` | ATR(14)/close is above its trailing 90-day median |
| `funding_extreme` | last funding is in the lowest 20% of its trailing 90 days for a long, highest 20% for a short |
| `btc_aligned` | the last confirmed BTC structure break on the setup timeframe points to the trade side (altcoins only) |
| `rr_ge_2` | planned reward is at least 2R |

2 setups x 2 timeframes x 9 conditions x 2 directions (take, skip) =
**72 candidates, M = 72**. Underpowered candidates stay in M with p = 1.

Trade side is reported but is not a candidate: in a rising market "long" would
pass on drift alone.

## Evidence unit

One item is the mean NetR of all filled trades in one cluster on one side of the
condition. The cluster is the UTC day for 1h and the ISO week for 4h, because 4h
trades can last four days. A cluster can give at most one in-item and one
out-item. The minimum is 50 in-items and 200 out-items.

4h is the tight case: discovery has about 296 weeks, so a rare condition can miss
the minimum. It is then reported UNDERPOWERED, not rescued with a looser rule.

## Stages and gates

Each stage stops for owner review.

### A. Build the dataset

1. `lab episodes plan` writes universe, signals and conditions. It computes no
   outcome.
2. Report signal counts and `planned_items` for every candidate.
3. `lab episodes settle` writes discovery outcomes only.

Gate, all required:

- Two builds give the same digest.
- Truncation test: for 200 random signals, rebuilding from data cut at
  `decision_ms` gives identical signals and conditions.
- 40 random signals, 10 per setup and timeframe, are checked by eye on charts.
- Every missing input is NULL, and every gap in 5m data is listed.

### B. Calibrate R3 on the real structure (replaces 001c)

Null: sort the trades of one setup and timeframe by time and rotate all condition
labels together by one random offset, at least 10% of the sample from either
end. This breaks the link between condition and outcome while keeping streaks,
same-day correlation and the correlation between conditions.

- 1,000 rotations x 10 master seeds, `{4100 ... 4109}`.
- **PASS** when the share of rotations with at least one R3 promotion has a
  Wilson 95% lower bound <= 0.05 and upper bound <= 0.065, the same gate as 003.
  Rotations reuse the same outcomes, so this interval is approximate.
- Reported without a gate: the same share per single trade, and detection after
  adding 0.25R, 0.35R and 0.50R to one rotated candidate.
- **FAIL** stops the experiment. Stage C is not run.

### C. Discovery, one run

A candidate is a **survivor** when all of these hold:

1. Benjamini-Hochberg at q = 0.05 over M = 72 rejects its one-sided Welch test.
2. For take candidates, the in-condition mean is above 0 (one-sided, p <= 0.05).
3. **Drift control**, take candidates only: the in-condition mean beats matched
   random entries (same symbol, side, month, stop and target distance, 20 draws
   per trade) on paired cluster means, one-sided, p <= 0.05.

Items 1 and 2 are R3. Item 3 is new. Without it, a long-only bull market looks
like skill.

Always reported: never-enter, always-enter and random baselines, results per
year, per symbol and per side, and results at double slippage.

### D. Holdout, one run

The survivor list is frozen in `holdout_opens`, then holdout outcomes are
computed once. A survivor is **confirmed** when Benjamini-Hochberg at q = 0.05
over the survivors passes on the holdout and, for take candidates, the
in-condition mean is above 0. Fewer than 20 in-items or 40 out-items is
INCONCLUSIVE, which is not a pass.

A confirmed candidate may enter **paper only**, when the owner runs the import of
the Stage D result. Demo and live each need a separate approval. (Amended
2026-12-23, see "Amendments".)

## What is not allowed

- Changing a parameter, condition or split after seeing any outcome. A change is
  a new plan, and its candidates are **added** to M for the same discovery data.
- Opening the holdout twice.
- Using an LLM to detect signals or label conditions. A model may already know
  how 2020 to 2026 went.

## Work items

| PR | content | depends on |
| --- | --- | --- |
| 1 | this plan, schema, hash manifest | approved |
| 2 | e8 aggregation, detectors, conditions, truncation test | 1 |
| 3 | universe, `episodes plan`, count report | 2 |
| 4 | fill simulator, `episodes settle`, hand-computed fixtures | 3 |
| 5 | rotation null, R3 over all items, Stage B report | 4 |
| 6 | Stage C, then Stage D after review | 5 passes |

No new dependency, exchange call or production package change. The only network
step is the existing public archive sync, run by the owner on the VPS:

```sh
# 1. daily bars for every USDT perpetual, to pick the universe
bin/tetik dataset sync --interval 1d --no-funding --from 2020-01 --to 2026-11
# 2. 5m bars and funding for the picked symbols
bin/tetik dataset sync --interval 5m --symbols LIST --from 2020-01 --to 2026-11
```

## Owner decisions

All seven were approved as proposed on 2026-12-22.

| # | question | answer |
| --- | --- | --- |
| 1 | R3 on all discovery items instead of the first 250 to 400? | yes |
| 2 | Day or week clusters as the evidence unit? | yes |
| 3 | Replace the 001c shuffle with rotation? 001-plan.md stays as history. | yes |
| 4 | Accumulate M over later plans on the same data? This tightens approved change 4 in 003. | yes |
| 5 | Add the drift control on top of R3? | yes |
| 6 | Universe of 10 by volume, re-picked quarterly? | yes |
| 7 | Slippage of 2 bps for BTC and 5 bps for others until measured? | yes |

## Amendments

Decided by the owner on 2026-12-23, before any outcome was read.

1. **Stage D.** The text was "may enter shadow mode only. Paper and demo keep
   their own gates." Now running the import is the owner's approval for paper
   only. See ADR 0014.
2. **Universe size.** 20 symbols instead of 10: "the 9 USDT perpetuals" became
   "the 19", and the schema allows ranks up to 20. Same ranking rule. Reason:
   sample size. This replaces answer 6 below "Owner decisions". The family stays
   at 72 candidates, M = 72.
3. **Holes in the daily archive.** At most five of the 180 days may be missing,
   for a symbol whose first daily candle is on or before the start of the window
   and that still trades at its end. The median uses the days that exist. See
   ADR 0016, option B.
4. **Crypto only.** Commodity, stock and index contracts are excluded in every
   quarter. ADR 0016 has the explicit list.
5. **Previous-day extreme already reached.** A previous-day extreme is a target
   only if price has not reached it since 00:00 UTC before the decision. Use
   only 5m bars that closed by the decision. If it was reached, use the next
   unswept pool, or give no signal. See ADR 0017, option B.
