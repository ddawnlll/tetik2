# 0005: Conservative opening equity reconstruction

- Status: approved by owner, 2026-11-14
- Cards: T19a/T19, issue #20

## Governing rule

When opening equity is uncertain, choose the outcome that trips the breaker
earlier or blocks new entries, never one that delays the breaker.

## Decision

Record equity, wallet plus unrealized P&L, at the first tick at or after UTC
midnight. This is the only full-trading path when a position was open at midnight.

Reconstruction uses fully paginated exchange income and user trades since UTC
midnight. Calculate midnight signed quantity as current signed quantity minus
the net signed fills since midnight. Only if that quantity is exactly zero may
opening equity be reconstructed as current wallet balance minus the sum of all
income. A nonzero midnight quantity or incomplete history requires plan-only
until a new midnight snapshot or an owner-set opening. Do not estimate midnight
unrealized P&L from historical prices.

For non-atomic exchange reads, compare income and trades around an account read,
including account update time and position. Accept only a consistent interval;
retry at most three times with short backoff. Failure, incomplete pagination,
clock skew, or persistent inconsistency requires plan-only. Mocks must exercise a
fill between reads that stabilizes on retry and a never-stable sequence.

Regardless of plan-only, a tripped breaker, unreadable store, or other guard
denial, admit verified reduce-only actions that close or shrink an existing
position and stop/target management for an existing position. Never admit a
quantity that would reverse or increase exposure. T27/T28 will connect the
admission API to action handling; this change does not wire a live trading path.
