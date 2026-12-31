# 0018: Profit-locking stops, monotonic non-widening, and demo boundary

- Status: implemented for guard, paper trading, and protection mark-aware API; demo entry behavior unchanged pending explicit owner approval
- Supersedes open defect in: `docs/legacy/adr/0009-question-trailing-stop-bound.md`
- Date: 2026-12-29

## Context

Two concrete defects blocked carrying winning trades and allowed unguarded stop widening:

1. `guard.management` (`set_stop`) checked `|entry - stop| <= |entry - crash_stop|` even when `stop` sat on the winning side of `entry`, rejecting profit-locking stops on runners. It also did not compare `stop` against the position's existing stop, relying solely on prompt wording to prevent widening.
2. `protection.goodStop` required `losing(p, t.Price)`, treating breakeven and profit-locking stops as unprotected so a watchdog could overwrite a profit-locking stop with a crash stop.

## Decision

1. **Two-case stop bound (integers only):**
   - For a risk stop on the losing side of entry or exact breakeven (`stop <= entry` for long, `stop >= entry` for short), keep `|entry - stop| <= |entry - crash_stop(entry, max_leverage)|` (which is always satisfied at breakeven, where distance is `0`, while still requiring protective orientation against current market price).
   - For a strictly profit-locking stop (`stop > entry` for long, `stop < entry` for short), require `stop` strictly on the protective side of the current market price and `|market - stop| <= |entry - crash_stop(entry, max_leverage)|`.
2. **Code-enforced non-widening:**
   - When the current stop is known (`Account.Stop > 0` in `guard`, or an existing authoritative stop in `protection.AdjustAt`), moving the stop in the adverse direction is denied (`stop_widening_forbidden`).
3. **Protection recognition:**
   - `protection.Protected` recognizes any reduce-only, full-coverage `STOP_MARKET` trigger at or tighter than the crash stop (including breakeven and profit-lock), and checks protective orientation against `Snapshot.Mark` when supplied.
4. **Demo boundary preserved:**
   - `protection.StopFor`, `protection.Ensure`, and `protection.Adjust` (zero-mark initial-entry path used by `core --demo-entry`) retain their existing losing-side semantics until separately owner-approved for demo trailing stops.
