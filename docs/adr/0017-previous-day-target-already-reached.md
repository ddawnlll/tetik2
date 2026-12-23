# ADR 0017: a previous-day target that price has already reached

**Status:** decided by the owner on 2026-12-23: **option B**. Implemented in #31.

## Decision

The owner chose **option B** on 2026-12-23: skip a previous-day extreme that
price already reached between 00:00 UTC and the decision. Use only 5m bars that
closed by the decision. If it was reached, use the next unswept pool, or give no
signal when there is none. See the amendment in `docs/lab/004-plan.md`.

## The question

The two sources disagree about the target of a signal:

- `docs/lab/004-plan.md`: "nearest opposite **unswept** pool".
- Issue #15: the nearest price among **unswept** equal highs **and the previous UTC day's high** (mirrored for shorts).

The code follows #15. An equal pool must be unswept. The previous day's extreme is used
even when price already reached it earlier on the same day, before the decision.

This is not a lookahead, and no fill is optimistic because of it. The entry limit still
has to fill first, and the target must then be reached after the fill.

## How often

The table below is the pre-change measurement used for this decision: armed
discovery signals on main before option B whose previous-day target was touched
between 00:00 UTC and the decision. Counted from 5m candles before the decision,
without reading any outcome.

| setup | timeframe | signals | target already reached |
| --- | --- | --- | --- |
| sweep_reversal | 1h | 507 | 42 |
| sweep_reversal | 4h | 31 | 15 |
| target_first_fvg | 1h | 4,711 | 693 |
| target_first_fvg | 4h | 624 | 87 |
| all | | 5,873 | 837 (14%) |

After option B, discovery armed signals are 515 (`sweep_reversal` 1h), 59 (4h),
4,735 (`target_first_fvg` 1h) and 834 (4h), 6,143 in total; see
`docs/lab/004-counts.md`. A reached previous-day target now falls back to the next
unswept pool or no target, so these armed counts differ from the pre-change column.

## Options

- **A. Keep the rule of #15.** Add one sentence to the plan as a dated amendment. No rebuild.
- **B. Skip a previous-day extreme that was already reached (chosen).** Use the next unswept pool,
  or give no signal when there is none. This follows the plan's wording. It needs a plan
  amendment, a new episode build, new digests and 40 new charts. The number of signals
  changes, and planned rewards get larger.

## Decide before reading any result

The Stage A report counts exits by target and stop. It exists on the lab host as
`var/lab/stage-a.md`, but it stays out of the pull request until this is decided.
Its author has seen those totals, so the author makes no recommendation from them.
Without them, B is closer to the approved plan and A is closer to the approved card.
