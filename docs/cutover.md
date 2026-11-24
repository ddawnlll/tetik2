# Go cutover checklist

**Status: offline and paper only. Do not replace the Rust process.** No demo or production trading credentials are required for the offline checks. Rust acceptance evidence does not count as acceptance of this binary.

## Offline rehearsal

1. `go test -count=1 ./...`, `go test -race -count=1 ./...`, and `go vet ./...` must pass.
2. Build with `CGO_ENABLED=0 go build -trimpath -o bin/tetik ./cmd/tetik`. Run `doctor --config-only`, `prompts-check`, and `shadow --scenario same-candle`. The last command must show zero signed endpoints, two paper fills, and no open position.
3. Use copies of the reference ledger, an archive, and a Zstandard recording, never writable shared files. Compare replay hash, counts, net outcome, migrated schema, and coverage against the Rust fixtures.
4. `core` and `watchdog` without demo flags must reject. `watchdog --demo`, `core --demo-reconcile`, and `core --demo-protect` must reject `BINANCE_ENV=live`. `radar-exec --execute` must reject before touching state.
5. Exercise local HTTP fixture failure cases: ambiguous maker POST without resend, wrong-side/stale/missing data, mismatched fills and position with unchanged cursor, lock contention, halt followed by resume in the same process, and independent stop installation before cancellation.

## Before signed demo acceptance

- Implement and review a full guarded demo supervisor. It must use authoritative permissions, isolated one-way mode, leverage and margin/account evidence, verifiable opening balance and strict market freshness at dispatch, and block on ambiguity even across crashes. Never adopt an unknown order or infer a confirmed flat state from a missing response.
- `doctor --demo-risk` independently reconstructs UTC opening equity using read-only signed demo requests. It rejects incomplete history, unsupported precision, changing account evidence and unprovable midnight positions. It neither writes a baseline nor authorizes entry.
- On a dedicated flat demo account, verify instrument filters, the exact post-only response, partial and asynchronous fills, protection installation, cancellation/close responses, duplicate fills, reconnect, and ambiguous write recovery. Verify that conditional-order child fills can be linked to their reduce-only orders. Do not run these write tests against the production URL.
- Rehearse an independent watchdog takeover with a killed core and stale heartbeat, including network timeouts, persistence errors, an exchange stop rejection and emergency close. A loopback fixture or `doctor` output is not exchange acceptance.

## Before production acceptance

- Compare the complete Trader tool and dossier behavior, memory/reviewer workflows, operational APIs, directives, data and report formats, and production watchdog ownership with the reference. The Go paper dossier includes confirmed swings, unfilled five-minute gaps, merged liquidity pools with one-close sweeps, a 15-minute volume profile, candle-body CVD, settled funding, and five-minute open-interest changes when available. True per-trade order flow, CVD divergence, liquidations, and order blocks are absent. Owner-reviewed lesson evidence and bounded prompt recall are supported for isolated paper, but reviewer automation is not. Full Kasa parity and radar execution remain absent.
- Review the owner risk envelope and every venue write with the owner. Do not add production routes as a side effect of enabling demo. Document exclusive ownership, the deployment artifact and configuration, the runbook for outages, and a rehearsed rollback using a verified backup.
- Obtain explicit operator sign-off for a separate cutover. Require zero unmanaged positions and orders, one writer per account, confirmed exchange-side protection, monitored alarms, and a rollback that never opens exposure or cancels the only protective stop. Keep the legacy service available for the approved rollback, never acting concurrently on the same account.
