# 0004: T19 exchange reconstruction and integration

- Status: approved by owner, 2026-11-14
- Card: T19a prerequisite for T19, issue #20

## Decision

Use the exchange, not the ledger, to reconstruct a missing opening balance. Read
all income types for the entire interval from UTC midnight to the current time,
with complete pagination, and subtract their integer sum from the current wallet
balance. Use the balance measure specified for the breaker. If it is equity,
compare the opening balance with wallet balance plus unrealized P&L. REST failure,
incomplete pagination or clock skew must cause plan-only mode. Ledger gap-free
coverage is not a requirement for reconstruction.

Define balance and income source traits in guard. Add an implementation to the
existing Binance client without changing existing public signatures, and use
mock fixture responses in tests, including pagination and failed pages.

Register a guard-state migration in the ledger migration runner and test fresh
and existing database upgrades. Add a Guard admission API that owns the store,
sources and clock, and uses persisted state before the existing pure check. The
frozen pure check signature is unchanged. T27 and T28 must use Guard::admit for
admission. Feed accessors may be added if needed for balance and unrealized P&L.

T19a is a separate PR, merged only after CI passes. T19 follows on top. Existing
owner-controlled envelope values and fail-closed behavior are not weakened.
Changes to an existing public signature in another crate, live-trading paths, or
the envelope values require stopping for owner input.
