# 0010: Question: which leverage the crash stop uses when the core is dead

- Status: open question for the owner; no code change until answered
- Cards: #108, #109 (T48-fix), #110 (T19-fix-2)
- Date: 2026-11-15
- Decided by: owner. This ADR records a measured deviation from the envelope's
  wording and the options.

## Context

Two programs place the crash stop for a position that has none: the fill reflex
inside `tetik-core`, and the watchdog that runs when the core is dead. Both call
one function, `guard::envelope::crash_stop`, with `envelope.max_leverage()`:

```text
distance = ceil(entry * crash_stop_fraction_of_liq / max_leverage)
```

Night-shift audit finding (P1, safety-conservative): the envelope says the stop is
a share of **the liquidation distance**. For a position opened at 5x, that distance
is about 20% of the entry, and 85% of it is 17%; the code places the stop at
`0.85 / 20 = 4.25%`, four times tighter than the owner asked for. The position is
protected more tightly than intended, never less.

Why the code uses the maximum: `exec::Position` carries side, size, entry and mark,
but no leverage (`crates/exec/src/lib.rs`). Reading the real leverage costs a
`positionRisk` round trip at exactly the moment the watchdog is trying to protect a
naked position, and a failed read would leave the stop unplaced.

## Options

1. **Keep `max_leverage` (today).** The stop is always inside the liquidation
   distance, because the maximum permitted leverage gives the shortest distance the
   envelope allows. Cost: at low leverage the stop is tighter than the owner's
   formula, so a normal pullback closes a position the owner would have kept.
2. **Use the position's real leverage.** `Position` gains a `leverage` field from
   the account snapshot; both call sites pass it. The stop matches the owner's
   formula exactly. Cost: the snapshot must carry leverage (a field plus parsing),
   and a snapshot without it must fail closed to option 1.
3. **Use the real leverage when it is known, `max_leverage` otherwise.** This is
   option 2 with an explicit fallback, and it is what I would implement.

## Measurement to decide

The demo acceptance run closed 42 candles in 30 minutes without a position, so this
decision has no field data yet. The question can be answered on paper: at 5x, a
4.25% stop versus a 17% stop changes how often a normal pullback closes a position,
and the T37 gym can replay both once recordings exist.

## Decision needed from the owner

1. Option 1, 2 or 3.
2. If 3: is a missing leverage in the snapshot a reason to skip the stop and close
   the position at market instead (safer), or to fall back to `max_leverage`?

Note: this ADR is adjacent to #110 (maintenance margin in the liquidation
distance). If the owner answers #110 with "include the maintenance margin", the
formula here gains the same term and both cards should be implemented together.
