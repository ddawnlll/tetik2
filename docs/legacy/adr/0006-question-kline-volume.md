# ADR 0006: how to store kline volume

- Status: accepted (owner decision, 2026-11-14): option A
- Card: T06-fix (#87)

## Context

`Kline.volume` is `core::Qty`. `Qty` is the order-quantity type: it parses only
up to the symbol's lot step (0.001 BTC) and rejects anything finer. Binance
reports kline base-asset volume finer than the lot step, so
`qty "0.0008": more fractional digits than the lot size allows` stops the market
stream on its first candle. The T28 shadow acceptance therefore saw no `Market`
events and proved less than it looked like it did.

Volume is a statistic, not an order size. It feeds VWAP, CVD, the volume
profile and the chart bars, and it must never reach an order.

`docs/DESIGN.md` does not name the representation. AGENTS.md rule 3 says floats
are allowed for statistics and indicators, and forbids floats for prices and
quantities.

## Option A: `core::Volume`, an integer in 1e-8 base units (recommended)

```rust
pub struct Volume(i64); // satoshis of the base asset

impl Volume {
    pub fn from_str_exact(text: &str) -> Result<Self, ParseError>; // up to 8 dp
    pub const fn from_sats(sats: i64) -> Self;
    pub const fn sats(self) -> i64;
    pub fn as_btc_f64(self) -> f64; // for indicators only
}
```

- Canonical JSON stays integer, so the ledger and the cache prefix see no floats.
- Volume profile, CVD and the chart keep integer arithmetic (`sats()` replaces
  the current `lots()`), so the POC/value-area code does not change shape.
- Cost: a new core type, `Kline.volume` changes type, feed and gapfill parse with
  it, and roughly fifteen test fixtures change constructor
  (`Qty::from_lots(1_000)` -> `Volume::from_sats(...)`). Touches
  `crates/core`, `crates/feed`, `crates/signals`, `crates/chart`.

## Option B: `f64` on `Kline`

- One-line parse, no new type.
- Floats enter every event that carries a kline, including the ledger rows that
  replay reads, and the plan's money rule is integer-only everywhere else. Sums
  over minutes are order-dependent again.

## Decision

The owner chose **option A** on 2026-11-14: an integer `core::Volume` in 1e-8
base units. Implemented by T06-fix (PR #111).

## Recommendation (as written before the decision)

Option A. It keeps every stored number integral, matches the way prices and
quantities are already handled, and gives the indicators one explicit conversion
point (`as_btc_f64`) instead of scattering casts.

## What is blocked on this answer

- The type choice above (A or B).
- `T06-fix` also cannot be finished without demo credentials: its Done-when runs
  `tetik-core shadow-acceptance 3` against the demo environment, and this
  session's shell has no `BINANCE_API_KEY`/`BINANCE_SECRET`, so the second half
  of the card cannot be evidenced here.

Once the owner answers, T06-fix becomes a normal card: change the type, fix the
parse sites, update the fixtures, add the two regression cases (`0.0008`,
`123.456789`), and run the acceptance with keys available.
