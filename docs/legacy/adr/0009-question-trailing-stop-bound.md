# 0009: Question: which distance bounds a stop that locks in profit

- Status: open question for the owner; no guard change until answered
- Cards: #119 (T19-fix-4), #122 (trailing stop)
- Date: 2026-11-15
- Decided by: owner. This ADR records a defect, one proposal and the decisions needed.

## Context

`guard::check::set_stop` accepts a stop only when it protects the position and
sits no farther from the **entry** than the crash-stop distance
(`crates/guard/src/check.rs`, `set_stop`):

```text
bound    = |entry - crash_stop(entry, max_leverage)|
distance = |entry - stop|
deny "stop_beyond_crash"  when distance > bound
```

At 20x with the owner's values, the bound is 29,750 ticks on a 700,000 tick
entry.

Measured evidence (issue #119, comment 6886542660): long entered at 700,000,
price at 750,000, agent asks for a stop at 740,000. The stop is 40,000 ticks from
the entry and only 10,000 ticks below the current price, and it locks in 40,000
ticks of profit. The guard answers `Deny { clause: "stop_beyond_crash" }`.

The rule is correct for a stop on the losing side of the entry: it keeps the
position no less protected than the envelope's fallback. It is wrong for a stop on
the winning side, where the entry distance says nothing about the risk that
remains. Today the agent's only way to protect a runner is to close it, which is
the opposite of what a trailing stop is for.

## Proposed rule (integers only)

Two cases, decided by whether the stop is on the winning side of the entry:

1. **Risk stop** (stop on the losing side of the entry): keep today's rule,
   `|entry - stop| <= bound`.
2. **Lock-in stop** (stop on the winning side of the entry): bound it against the
   current market price instead, and require the stop to stay on the losing side
   of that price:
   - `stop` below `market.last` for a long, above it for a short (the existing
     `stop_is_protective` predicate);
   - `|market.last - stop| <= bound`, the same `bound` computed from the entry so
     the owner's fraction still sets one number.

Why the same bound: the crash stop is the owner's statement of how much of the
liquidation distance may be given away. Measuring from the current price keeps
that meaning for the risk that is still open, and cannot increase the maximum
loss from the current price beyond the bound.

Consequence to accept: a lock-in stop may sit farther from the entry than the
bound (it holds profit that already exists), so the pair
(entry, stop) no longer proves the position is inside the envelope. The proof
becomes (current price, stop), which is the one that matters at the moment of the
call.

## Alternatives

- **Keep the entry bound.** Then the guard should say so explicitly and the prompt
  should tell the agent that trailing stops beyond the bound will be refused and a
  partial close is the supported way to protect a runner.
- **Tighter of the two bounds.** Safest, but it restores the refusal for exactly
  the case that matters.

## Decisions needed from the owner

1. Accept the two-case rule above, keep the entry bound, or take the tighter of
   the two.
2. Confirm the bound stays `crash_stop_fraction_of_liq` of the liquidation
   distance at `max_leverage` for both cases (it is one number today).

## Related question in the same area

`cancel` is unconditional management after #115, so the agent can cancel its own
`sl-`/`tp-` algo while a position is open. The T48 watchdog re-places a stop or
closes a naked position within its interval, so exposure is bounded, but the
window exists. Options: refuse cancelling a protective algo while a position is
open, refuse only when no replacement stop is placed in the same step, or keep the
current behaviour and rely on the watchdog. This ADR asks for that decision too;
no code changes until it is answered.
