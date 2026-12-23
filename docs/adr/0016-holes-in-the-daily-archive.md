# ADR 0016: Holes in the daily archive and the universe of experiment 004

Status: **decided by the owner on 2026-12-23, before any outcome was read.**

## Decision

1. **Option B:** at most five of the 180 days may be missing.
2. **Crypto only:** all commodity, stock and index contracts are excluded in every
   quarter. The list is below.
3. **20 symbols instead of 10:** BTCUSDT and the next 19 by the same ranking rule.
   The reason is sample size. All 72 candidates and M = 72 stay.

The settled outcomes of the old universe are deleted unread, and the dataset is
built again from nothing. Plan 004 has the matching dated amendments.

### Excluded contracts

The list covers every contract of these kinds that has its first daily candle by
2026-04-04, 180 days before the last quarter of the experiment. A contract that was
listed later cannot enter any quarter.

"Still trades at the end of the window" means that the candle of the last day before
the quarter exists. Later candles are not used. No symbol near the top 20 has a hole on
such a day, so this choice changes no quarter.

| Contract | Kind | What it follows |
| --- | --- | --- |
| `BZUSDT` | commodity | Brent crude oil |
| `CLUSDT` | commodity | WTI crude oil |
| `COPPERUSDT` | commodity | copper |
| `NATGASUSDT` | commodity | natural gas |
| `PAXGUSDT` | commodity | gold, through the PAX Gold token |
| `XAGUSDT` | commodity | silver |
| `XAUTUSDT` | commodity | gold, through the Tether Gold token |
| `XAUUSDT` | commodity | gold |
| `XPDUSDT` | commodity | palladium |
| `XPTUSDT` | commodity | platinum |
| `AMZNUSDT` | stock | Amazon |
| `COINUSDT` | stock | Coinbase |
| `CRCLUSDT` | stock | Circle |
| `EWJUSDT` | stock | fund of Japanese stocks |
| `EWYUSDT` | stock | fund of South Korean stocks |
| `GOOGLUSDT` | stock | Alphabet |
| `HOODUSDT` | stock | Robinhood |
| `INTCUSDT` | stock | Intel |
| `METAUSDT` | stock | Meta Platforms |
| `MSTRUSDT` | stock | Strategy |
| `NVDAUSDT` | stock | Nvidia |
| `PAYPUSDT` | stock | PayPay |
| `PLTRUSDT` | stock | Palantir |
| `TSLAUSDT` | stock | Tesla |
| `ALLUSDT` | index | all USDT perpetuals of the exchange |
| `BLUEBIRDUSDT` | index | BNB, DOGE and MASK |
| `BTCDOMUSDT` | index | Bitcoin against large altcoins |
| `DEFIUSDT` | index | DeFi tokens |
| `FOOTBALLUSDT` | index | football fan tokens |

The kinds were taken from public launch announcements and news, not from prices or
results. `XAUTUSDT`, `BTCDOMUSDT` and `FOOTBALLUSDT` had the weakest sources.

**Judgement call:** `PAXGUSDT` and `XAUTUSDT` are crypto tokens, but their price is the
price of gold. They are treated as commodities.

## Problem, as described before the decision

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
removed, BZUSDT would enter, which looks like Brent oil. Many stock contracts were
listed in 2026; the largest, such as SNDKUSDT (first daily candle 2026-04-07), are too
young for 2026-10-01 by a few days. The plan speaks of altcoins, but its written rule
allows all of these. They affect only the holdout, so this must be decided before
Stage D. Recommendation: exclude the whole class of commodity, stock and index
contracts with an explicit list that is approved before the holdout is opened.
