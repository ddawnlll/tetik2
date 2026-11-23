# 0003: T19 guard persistence

- Status: approved by owner, 2026-11-14
- Card: T19, issue #20

## Decision

Implement a guard state store with SQLite and in-memory implementations. Persist
UTC day snapshots, their integer opening balance, recording timestamp and source
(`Recorded`, `Reconstructed`, `Bootstrap`, or `OwnerSet`), and persist the daily
breaker latch, timestamp and reason code. An unreadable store fails closed.

At the first tick on or after UTC midnight, persist a recorded exchange balance
before allowing checks for the new day. A restart uses the existing snapshot. On
first-ever start without ledger history, bootstrap from the current balance. If
history exists but today's snapshot is missing, reconstruct according to the
exchange-income decision in ADR 0004. Otherwise permit only
planning, exits and stop management until the next UTC snapshot, unless the owner
sets an opening balance using `tetik-cli guard set-opening --amount <x>`, which
must also log an owner event.

Trip the breaker at loss greater than or equal to 25% of the opening balance,
using exact integer comparisons. Persist it immediately and retain it across
restarts and recoveries until the next day's snapshot resets it.

## Approved scope

In addition to T19's original files, the owner authorizes `crates/guard/**`, one
new migration in the ledger migrations directory, the small CLI subcommand in
the existing CLI module, tests, and this ADR. Do not change existing public core
or ledger signatures. The T05A contracts in other crates remain frozen.

## Verification

Test recorded restart, clean reconstruction, gap and plan-only behavior,
bootstrap, persisted trip across restart, midnight reset, unreadable store and
the previously requested exact boundaries and envelope invariants. Any rule not
proved must be reported as a gap in the PR.
