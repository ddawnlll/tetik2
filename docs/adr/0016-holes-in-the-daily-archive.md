# ADR 0016: Holes in the daily archive and the universe of experiment 004

Status: **OPEN, owner decision needed before Stage B is run on real data.**

## Problem

Plan 004 ranks a symbol only when it has a daily candle on all 180 days before a
quarter. The public Binance archive itself has no data for about 49 symbols on
2022-02-26 to 02-28 and 2022-04-01 to 04-02, in the `1d` and in the `5m` files.
BTCUSDT is complete. The affected symbols therefore leave the universe for the
quarters 2022-Q2 and 2022-Q3, although they traded all the time:

| Quarter | Dropped, although in the top nine by volume |
| --- | --- |
| 2022-04-01 | LUNA, SOL, FTM, SAND, XRP |
| 2022-07-01 | SOL, FTM, NEAR, XRP |

Lower-ranked symbols take their places. LUNA is lost in the quarter in which it
collapsed, so the universe is no longer free of survivorship bias there.
`docs/lab/004-counts.md` lists every case.

No fill, return or profit was computed when this was found.

## Options

- **A. Keep the rule as written.** This is what the code does now. Simple, but it
  removes large symbols because of a download defect.
- **B. Allow at most five missing days in the 180** and take the median over the
  days that exist. This keeps the listed symbols. The 5m holes remain and restart
  the detectors, as for any gap. It needs a small change of the approved plan and
  its hash.
- **C. Fill the days from another source.** This needs a new download that the
  plan does not allow, and new checks.

**Recommendation: B.** It is decided from data completeness alone, before any
result exists.

## Second question: commodity contracts

XAUUSDT enters the universe on 2026-07-01. XAUUSDT, XAGUSDT and CLUSDT are in it
on 2026-10-01. They look like gold, silver and oil, not altcoins. The written
rule allows them. They affect only the holdout, so this must be decided before
Stage D. Recommendation: exclude them.

## Until the decision

The code follows the plan literally. Nothing was changed in
`docs/lab/004-plan.md`.
