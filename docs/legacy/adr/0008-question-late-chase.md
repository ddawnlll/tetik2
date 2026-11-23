# 0008: Question: late-chase short cooldown after a taker-buy 1m close

- Status: open question for the owner; research and replay only, no gate
- Card: #114 (field lesson / P1)
- Date: 2026-11-15
- Decided by: owner. No hard gate ships without owner approval and replay
  numbers.

## Context

The field lesson in #114 records a late short into an already extended
downward move. The setup reference was 69.07, the actual market entry was
68.70, and the stop at 69.24 was hit. The gross reward to TP1 was about 0.093R
before costs, and the reported 1m range was wider than the stop distance. The
case is an external SOLUSDT incident, not proof of intent by any market
participant and not a proven Tetik edge.

The hypothesis to test is narrow and mechanical:

> After a fully closed 1m candle whose taker-buy share is at least 0.60, block
> new SHORT entries during the immediately following 1m candle. A new
> qualifying candle restarts the one-candle prohibition.

This is an entry-only hypothesis. It must never suppress protective stops,
exits, reduce-only actions, watchdog interventions, or management of an
existing short. It does not apply to longs.

## Data definition and timing

For a final closed 1m candle `[T, T+60s)`, define

```text
tb = taker_buy_base_volume / total_base_volume
```

where both quantities are in the same base-asset unit. `tb >= 0.60` is compared
with integer arithmetic after cross-multiplication (for example,
`5 * taker_buy >= 3 * total` for exactly 0.60), never with a float price or
quantity.

The current core candle has no taker-buy field:

- `core::Kline` carries only total `volume` and trade count
  (`crates/core/src/event.rs:71-92`).
- The Binance kline decoder reads only the `v` field
  (`crates/feed/src/streams.rs:452-491`); it does not read the kline `V`
  field for taker-buy base volume.
- `core::AggTrade` does carry `qty` and `buyer_is_maker`
  (`crates/core/src/event.rs:94-104`), so taker-buy volume can be reconstructed
  by aggregating trades into 1m buckets.

The data source is therefore an explicit owner decision:

- add `taker_buy_volume: Volume` to `Kline`, parsed from Binance field `V`; or
- aggregate `AggTrade` frames into 1m buckets and compute the ratio there.

Whichever source is chosen, the replay path must be able to reproduce the same
numerator and denominator from the T36 recordings. If the recordings do not
contain the field or the raw trades, the rule cannot be measured.

Timing is strict:

- A trigger candle `[22:13:00, 22:14:00)` that is final at 22:14:00 blocks new
  SHORT entries during `[22:14:00, 22:15:00)`.
- After 22:15:00, a short may be reconsidered only under a fresh preflight, all
  existing risk gates, and no newer qualifying candle.
- Consecutive qualifying candles extend the prohibition by one candle each.
- Only the final closed flag counts. A provisional candle, a late completion
  after the cooldown has expired, or an out-of-order event must not
  retroactively invalidate an order that was already placed.
- Missing data, a zero denominator, a provisional candle, or an unknown source
  freshness is `UNKNOWN`, not `tb = 0`.

The candidate rejection code is `SHORT_BLOCKED_TAKER_BUY_COOLDOWN`. A rejection
should record the trigger candle, `tb` numerator and denominator, threshold,
expiry time, and source freshness in the ledger and in the explanation the
model sees.

## Measurement plan

This rule is a hypothesis, not an established edge. It must first exist as a
shadow-only analyzer and a replay experiment.

1. **Data.** Use deterministic T36 recordings and the T37 replay/gym harness
   (issue #37). Include multiple regimes (trend, range, transition), sessions,
   volatility buckets, and the external SOLUSDT incident as a labelled fixture.
   Include enough independent days and trades to avoid selecting a rule from a
   handful of cases.
2. **Arms.** Compare the disabled baseline against:
   - the owner-proposed `tb >= 0.60`, one-candle cooldown;
   - sensitivity arms around the threshold (for example 0.55, 0.60, 0.65) and
     duration (one and two candles);
   - a no-cooldown arm and, if useful, a long-side mirror as a diagnostic only.
3. **Metrics.** Per regime, session and arm: blocked shorts, avoided stopped
   shorts, missed profitable shorts, net R after fees, funding and a
   conservative fill bound, trade count, coverage, win rate, expectancy, max
   drawdown, tail loss, and the fraction of `UNKNOWN` candles. Report both
   in-sample and a sealed out-of-sample window.
4. **Evidence required before promotion.** The rule must reproduce the incident
   in replay, improve net R after costs on the sealed out-of-sample window, and
   not destroy coverage beyond the owner-approved limit. The sample size,
   confidence interval, acceptable missed-winner rate and minimum effect size
   are owner decisions. A `NO_EDGE` result is acceptable and means no gate.
5. **Safety checks.** Tests must cover `tb=0.5999` (no cooldown), `tb=0.60`
   (cooldown), `tb=0.70` on the 22:13 candle (22:14 blocked, 22:15 eligible
   absent a newer trigger), consecutive qualifying candles, existing short
   exits and stops always allowed, partial candles, zero volume, stale feed and
   out-of-order events. No lookahead.

The data dependency is explicit: T36 recordings and the T37 replay/gym path
(issue #37). Without them, this ADR stays a hypothesis. Issue #113 (PR #116)
now supplies a real per-wake dossier, but this cooldown must still be exercised
end-to-end in replay before it is called live-ready.

## What will not happen

- No hard gate is added to production before the owner approves it and the
  replay numbers above exist.
- No change to `config/envelope.toml`, `crates/guard`, or `tests/safety/` is
  implied by this ADR.
- No timing or price-based block is allowed to suppress exits, stops,
  reduce-only actions, watchdog actions, or management of an existing position.
- The rule is not a universal ban on market orders and not a claim that the
  external SOLUSDT trade proves absorption or manipulation.

## Consequences

- If the hypothesis holds, it may avoid some late-chase shorts that are stopped
  by a bounce, but it will also miss some profitable shorts.
- The implementation needs either an additive kline field or an aggTrade
  aggregator, plus replay support for the chosen source.
- The threshold and duration are experimental parameters, not risk invariants.
  They must be configurable, shadow-capable, and removable without touching the
  guard.
- An `UNKNOWN` policy is required. Blocking on unknown data is more
  conservative but may reduce coverage; allowing on unknown data is less safe
  but keeps the existing gates in charge. The owner must choose.

## Owner decisions needed

1. Approve the hypothesis as a research candidate only, with no live gate.
2. Choose the data source: add `taker_buy_volume` to `Kline`, aggregate
   `AggTrade`, or another source. Fix the exact base-asset units and rounding.
3. Choose the `UNKNOWN` policy: allow with an alert, block new shorts, or
   require no-trade, and state whether it applies to demo, live, or both.
4. Approve the initial threshold and duration (`tb >= 0.60`, one candle) as
   experimental parameters, and confirm they stay configurable and shadow-only
   until promotion.
5. Approve the promotion criteria: minimum sample, sealed out-of-sample windows,
   net-R improvement after costs, acceptable missed-winner rate, coverage floor,
   and confidence requirement.
6. Confirm scope: entry-only, SHORT-only, never exits/stops/reduce-only/watchdog
   management.
7. Approve the implementation boundary after the ADR: likely
   `crates/signals` for the derived feature, `crates/agent/src/tools/preflight.rs`
   or `action.rs` for the gate, `crates/core` and `crates/feed` if the kline
   field is added, and `crates/replay` for measurement.
8. Confirm access to T36 recordings and the T37 harness, and whether the
   external SOLUSDT fixture can be stored in the repo as a labelled scenario.
