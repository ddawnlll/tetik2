# 0019 — Scope of the 100 USDT AI paper service

The owner requested autonomous paper operation with no exchange writes. The earlier research handoff describes multi-symbol allocations using exchange metadata. Legacy ADR 0012 leaves live multi-symbol precision unresolved. The checked-in BTC risk envelope remains authoritative for its own scope.

## Decision

Only the public-data simulator may run this allocation policy. The paper launcher passes no exchange credentials to its worker. DeepSeek proposes the allocation. Muse may revise a proposal on a regime change, stop review or drawdown alert. Go validates the result, controls exposure and protection, and reconciles the simulated book. A failed decision goes to cash. No tool has an execution bridge. Research playbook notes and hypotheses confer no policy authority or R3 promotion.

The existing research engine uses floating-point cross-sectional inputs and simulated balances. Its controls and accounting are insufficient for signed trading. No conversion of the BTC integer guard to research types is authorized. No new live or demo path is approved.

## Release boundary

Require owner-approved per-symbol integer precision and risk limits, validated margin and funding evidence, realistic execution and protection, independent incident drills and a successful forward evaluation before a separate production decision. No report, return threshold or command in this change grants that approval.
