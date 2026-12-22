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

## State of the results when this was written

The problem was found from data completeness alone. After that, the discovery
split was settled twice on the lab host to test the code of issue #17, with the
universe of option A. Those outcomes are stored in `var/lab/`. Nobody has read,
counted by result, or reported them, and no holdout signal has an outcome. The
Stage A report is held back until this decision, so that the choice stays blind.
After the decision the dataset is built again from nothing.

## Options

- **A. Keep the rule as written.** This is what the code does now. Simple, but it
  removes large symbols because of a download defect.
- **B. Allow at most five missing days in the 180**, only for a symbol whose
  first daily candle is on or before the start of the window and that still
  trades at its end. The median is taken over the days that exist. This changes
  exactly the two quarters above. The 5m holes remain and restart the detectors,
  as for any gap. It needs a small change of the approved plan and its hash, and
  a 5m and funding download for the symbols that are new, among them LUNA, FTM
  and SAND.
- **C. Fill the days from another source.** This needs a new download that the
  plan does not allow, and new checks.

**Recommendation: B.** It depends only on data completeness, and no result has
been looked at.

## Second question: contracts that are not crypto

XAUUSDT enters the universe on 2026-07-01. XAUUSDT, XAGUSDT and CLUSDT are in it
on 2026-10-01. They look like gold, silver and oil. If only these three were
removed, BZUSDT would enter, which looks like Brent oil, and stock contracts such
as SNDKUSDT are close behind. The plan speaks of altcoins, but its written rule
allows all of these. They affect only the holdout, so this must be decided before
Stage D. Recommendation: exclude the whole class of commodity, stock and index
contracts with an explicit list that is approved before the holdout is opened.

## Until the decision

The code follows the plan literally. Nothing was changed in
`docs/lab/004-plan.md`.
