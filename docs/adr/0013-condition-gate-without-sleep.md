# 0013: Condition gate without sleep, and a losing-streak lock that expires

- Status: accepted, owner decision 2026-12-22 (issue #12)
- Card: V3-01
- Supersedes: decision 2 of [legacy ADR 0011](../legacy/adr/0011-question-condition-tilt-inputs.md). Its other decisions stay in force.

## Problem

`tetik shadow --paper-tools` always enables the condition gate.

1. The gate scores Bad when the ledger has no `sessions` row with `reason = 'sleep'`. No Go code writes such a row, so every paper entry is denied with `condition_bad`.
2. Three consecutive losses also score Bad. Only a winning trade ends the streak, and no trade can open while the score is Bad. The lock is permanent.

## Decision

The owner decided both points on 2026-12-22:

1. **Sleep is no longer required for the agent.** With `[condition] require_sleep = false` sleep is not scored at all. Existing sleep rows do not change the score. The reason list says `sleep_not_required`.
2. **The losing-streak lock lasts 24 hours after the newest loss.** With `losing_streak_cooldown = "24h"` the streak scores Bad while `now < newest loss + 24h`. After that the reason list says `losing_streak_expired`. The streak itself is not cleared, so one more loss starts a new 24 hours. A closed trade that does not lose clears it, as before.

## What does not change

- The 25% daily breaker, the 12% policy loss limit, the tilt cooldown, and the risk, leverage and fee limits.
- Exits, reductions and cancels are never blocked by the condition score.
- An unreadable ledger still denies with `condition_unavailable`. A counted loss whose close time is zero, negative or in the future keeps the lock closed. As before, an episode without a close time (`NULL`) is not a closed episode and is not counted.
- The two keys apply to every user of the condition gate that loads `config/tetik.toml`. Today these are paper mode, the ledger scenario and `doctor`. A demo or live path needs its own owner approval before it uses them.
- Without the two keys, or with `require_sleep = true` and a zero cooldown, the gate behaves like the Rust reference. The golden fixtures are unchanged.
