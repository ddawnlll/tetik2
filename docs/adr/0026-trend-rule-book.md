# ADR 0026: Second rule book that trades with the trend

Status: **the owner asked on 2027-01-02 to keep developing the rule bot.** Paper only, public data, no credentials.

## Decision

`tetik radar sweep-paper --policy trend` runs a third 100 USDT account next to the book of ADR 0024, which stays unchanged. Same signals, symbols, costs and risk, with two differences:

- It trades only in the direction of BTC's trend: the last closed 1h price against the mean of the last 720 closes. An unknown trend opens nothing and is retried.
- Target 5R and hold 96h, instead of 3R and 48h.

## How it was chosen

Fixed before looking: exits 2R/24h, 3R/48h and 5R/96h, each alone and with four filters (BTC 30-day trend, the coin's 30-day trend, the coin's 200-hour trend, stop of at least 1%). The choice used 2023-07 to 2026-12 and took the variant whose worse period was best. 2021-07 to 2023-06 was not looked at before and was used once. To pass, the mean had to be above zero and above the base policy.

Result with the shipped code:

| window | policy | every signal | 100 USDT book | largest fall |
| --- | --- | --- | --- | --- |
| 2021-07 to 2023-06 (unseen) | base | +0.025R, n=455 | 119.33 | 77.03 |
| | trend | +0.021R, n=208 | 101.41 | 66.78 |
| 2023-07 to 2025-06 | base | −0.134R, n=518 | 62.68 | 53.51 |
| | trend | +0.114R, n=208 | 113.66 | 27.01 |
| 2025-07 to 2026-12 | base | +0.190R, n=467 | 190.08 | 24.71 |
| | trend | +0.349R, n=204 | 146.41 | 29.59 |

**The trend policy did not pass.** The first screening filtered finished trades and showed +0.050R on the unseen window. The shipped code can take a signal that an earlier, filtered position would have blocked; it gives +0.021R (t = 0.15), slightly below the base policy. The gains of the other two windows were used to choose it and are too optimistic.

It therefore does not replace the base book. It runs beside it because the forward comparison costs nothing. SXPUSDT had no data in the unseen window, and the size limits are today's.

Neither policy is ready for money: both lost about two thirds or more of the account at some point in 2021 to 2023. The rule of ADR 0024 applies to both books: no conclusion before 20 closed trades.
