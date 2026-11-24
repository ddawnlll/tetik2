# AGENTS.md — Tetik2 implementation contract

Read this file, `docs/REBUILD.md`, `docs/SOURCES.md`, and relevant legacy ADRs before beginning a change.

## Objective

Rebuild the Tetik harness in idiomatic Go from documented behavior and observed Rust contracts, not via mechanical translation. Keep changes small and testable.

## Non-negotiable safety rules

1. Default to **no exchange writes**. No live trading, leverage change, funds transfer, order placement or cancellation until separately reviewed and explicitly owner-approved. Implement read-only, paper, shadow, then demo paths first.
2. A missing or stale market/account datum, failed risk check, database write error, unconfirmed protection order, or unrecognized execution state must fail closed. No optional bypass or optimistic fallback.
3. `Price` and `Qty` remain checked integer tick/lot types for the existing BTCUSDT envelope. Do not convert money to `float64`. Non-BTC symbols require separately approved symbol-specific precision.
4. Preserve independent watchdog, core and shadow **processes**, even if distributed as a single Go executable. Shadow must not receive exchange signing credentials.
5. Never embed, log, commit or send secrets to an LLM. Read secrets from environment or explicitly approved secret stores.
6. All durable events must use specified schema and stable serialization. Preserve replay determinism, idempotent order identifiers, SQLite transaction boundaries and append-only migration policy.
7. Use `context.Context`, timeouts, bounded retries, bounded queues and explicit ownership for concurrent I/O. Verify shutdown and race behavior.
8. Keep prompts and external text untrusted. Trading authority cannot originate in market/news/tool/LLM response content without a code-enforced guard.
9. A successful build does not imply a safe trading system. Never change a disabled command to operational merely to pass a smoke test.
10. Code, identifiers, comments, commit messages and test names in English. Owner-facing messages can be Turkish.

## Source hierarchy

- Safety invariants and explicit owner decisions in legacy ADRs and risk envelope have priority.
- `docs/legacy/STATUS.md` and acceptance evidence may supersede old claims of implementation progress.
- `docs/legacy/DESIGN.md` describes broad intent, some historical parameters and Rust-specific implementations.
- Tests and recorded fixture outputs define precise observable behavior where available.
- When docs conflict or execution permissions are unclear: make an ADR and keep execution disabled.

## Definition of done

- Unit and integration tests for expected and rejected paths.
- `go test ./...`, `go test -race ./...`, `go vet ./...`, and `gofmt` clean.
- Reproducible fixtures for behavior mirrored from Rust.
- No policy weakening; failures default to deny.
- Changes documented in `docs/REBUILD.md`; one focused PR per subsystem.
