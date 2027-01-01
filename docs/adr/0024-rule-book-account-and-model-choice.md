# ADR 0024: Forward paper account of Strategy B, and model choice in the settings

Status: **requested by the owner on 2027-01-01.** Paper only. No exchange write, credential or live path is added.

## Strategy B paper account

`tetik radar sweep-paper` runs `radar.ScanSweepFlow` as a separate process with its own 100 USDT book. It does not touch the Trader's ledger, and the Trader does not see it.

The policy is frozen before the first forward trade. A book made with another policy is refused; a change needs a new directory and a new ADR.

- 20 symbols of the 2026-10-01 row in `docs/lab/004-counts.md`, closed 1h bars, one search per closed hour.
- Detector defaults, 3R target, 48h hold: the `3R/48h` variant of `docs/REBUILD.md`. The bar length was not written there; 1h is our reading, because the detector's constants are in hours.
- Market entry after the close, at most ten minutes late. 1% of the wallet at risk including fees and slippage, at most 5 positions and 3x total notional. Taker 5 bps on both sides, slippage 2 bps (BTC, ETH) or 5 bps, settled funding.
- A bar that touches stop and target is a stop. Step, minimum quantity and minimum notional come from public `exchangeInfo`. Prices, sizes and money are integers.
- Missing, late or non-contiguous data opens nothing and is retried. While an open position cannot be checked, no new one is opened.

## What history says (`tetik radar sweep-replay`, same code)

Every signal counted, symbols taken from the quarter that starts each window:

| window | trades | sum | mean | t |
| --- | --- | --- | --- | --- |
| 2025-07 to 2026-12 | 467 | +88.7R | +0.190R | +2.48 |
| 2023-07 to 2025-06 | 518 | −69.2R | −0.134R | −2.03 |

The first window agrees with the earlier report. The second was not examined before and loses. Together the 985 trades make +19R, close to nothing. **No lasting edge is shown.** The t values treat trades as independent; signals on many coins at once make them too optimistic. Symbols that no longer trade may have incomplete history.

The forward account therefore tests the rules; it is not evidence that they earn money. At least 20 closed trades and a lower bound above zero (`config/setups.toml`, `[promotion]`) are required before the result is discussed, and real money stays out of scope.

## Model choice

- `/api/models` lists the models of `config/models.toml` that have a usage budget and a stored key. The owner picks model and reasoning level for the Trader and for the desk. The console writes `model-choice.json` in the paper directory: names only, no keys, prices or limits.
- The Trader applies a change between two wakes, the desk before a session. The budget, price and call limits of the new model apply. An unknown model, or one whose key the process did not load, is refused and the running model stays.
- Guard, preflight and order rules do not depend on the model and do not change.
