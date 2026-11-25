# Autonomous Session Status

## Phase 1 — Stack Merge Results

### Merged PRs
| Repo | PR | Branch | Merge Commit SHA | Notes |
| --- | --- | --- | --- | --- |
| `ddawnlll/tetik` | #187 | `fix/condition-monotonicity` | `fc28bc2ba128619582705a6ad5e0d36fd8cc48bd` | `cargo test -p guard` green; branch deleted |
| `ddawnlll/tetik2` | #3 | `g00/rust-goldens` | `8db6f09608bd7d8f877dc6c955f1bba28475a3a9` | Local CI green; branch deleted |
| `ddawnlll/tetik2` | #5 (re-opened as #8) | `g00/refusal-goldens` | `5bae1ff2e51cab3193c12476b4aaae10aacc2aaa` | Auto-closed when #3 deleted base; re-opened onto `main` as #8; CI green; branch deleted |
| `ddawnlll/tetik2` | #6 | `g00/condition-tilt-and-fees` | `d5c4a3d7e1e10fb46591f8882e0b1c833eada7a9` | Retargeted to `main` before base deletion; CI green; branch deleted |
| `ddawnlll/tetik2` | #7 | `g00/config-thresholds-and-doctor` | `7a284d9833c575c2718c4b50e7cf1848afcf88db` | Retargeted to `main` before base deletion; CI green; branch deleted |
| `ddawnlll/tetik2` | #4 | `docs/honest-status` | `7e19515` (resolved `docs/cutover.md` keeping latest parity table) | CI green; branch deleted |
| `ddawnlll/tetik2` | #2 | `ci/local-ci` | `c179a9b4f38ec5538219cd57db6368b70ab74bf4` | Updated `scripts/ci.sh` to gate on ported tests + report absent count; CI green; branch deleted |

### Not Merged
- None in Phase 1 (all 7 PRs merged cleanly in exact order).
- Phase 2 PR (`feat/demo-entry-loop`) is deliberately **not merged** for owner review.

---

## Phase 2 — Signed Demo Entry Loop (Offline, Fake Exchange Only)

### Done
- **Host enforcement** (`internal/demoloop/client.go`): pinned to `https://demo-fapi.binance.com` at startup AND re-validated on every signed HTTP request (loopback allowed only when explicitly enabled in offline fake-exchange tests/rehearsal).
- **Credential isolation** (`internal/demoloop/client.go`): reads ONLY `TETIK_DEMO_API_KEY` and `TETIK_DEMO_API_SECRET`; refuses to start if either is missing even when `BINANCE_API_KEY`/`BINANCE_API_SECRET` are set.
- **Startup account verification**: verifies BTCUSDT-only, isolated margin, one-way mode (`dualSidePosition=false`, `positionSide=BOTH`), and at most one position; fails closed on any mismatch.
- **Durable step-by-step SQLite journal** (`internal/demoloop/journal.go`): `PRAGMA synchronous=FULL`, `WAL`, persisting every step before executing the next:
  `startup_verified -> decision -> guard_admit -> preflight -> risk_reservation -> confirm_each -> entry_submit -> entry_fill/entry_partial_fill -> stop_submit -> stop_confirmed -> exit_confirmed`.
- **Deterministic client IDs & idempotency**: SHA-256 derived `ent-...`, `sl-...`, `cl-...`; duplicate retries are blocked from the journal and never double-submit.
- **Fill / partial-fill / failure handling** (`internal/demoloop/loop.go`):
  - Full fill: places reduce-only `STOP_MARKET` and confirms via readback within `protection_deadline`.
  - Rejected stop or stop timeout past `protection_deadline`: immediately flattens reduce-only (`MARKET`, `reduceOnly=true`) and halts.
  - Partial fill: protects filled qty immediately (`stop_confirmed` before `maker_timeout_cancel`), then cancels remaining resting entry on timeout.
- **Restart reconciliation**: runs before any entry; open position without stop => places & confirms stop first (or flattens + halts); unknown order => cancels unknown order and halts.
- **Halt semantics**: latches `guard.Gate.Halt()`, persists halt in SQLite, cancels pending `ent-*` entries, blocks new entries, and leaves `sl-*` protective stops in place.
- **`--confirm-each`**: ON by default for the first 10 demo trades (`CLIConfirmer` and `TelegramConfirmer`); CLI `--confirm-each=false` is refused unless the owner explicitly sets `[demo]\nconfirm_each = false` in `config/tetik.toml`.
- **Offline rehearsal script**: `scripts/demo-rehearsal.sh` runs one full trade (entry -> stop -> exit) with `--confirm-each` against the in-process loopback fake exchange and prints all 11 journal entries.

### Not Done / Deferred for Owner Review
- Live demo balance/equity readback (`guard.Evidence`) is not yet wired to `/fapi/v2/balance` on `demoloop.Client` (see `DECISIONS.md` #6; `runDemoEntry` fails closed until wired).
- Interactive Telegram bot polling for `TelegramConfirmer` is exposed via callback interface (`TelegramConfirmer.Ask`) and tested with a mock callback, not wired to a live Telegram bot token.
- No calls were made to `https://demo-fapi.binance.com` or live Binance.

---

## Fake-Exchange Test Matrix (`internal/demoloop/loop_test.go` + `internal/runtime/demo_entry_test.go`)

| Test | Scenario | Result |
| --- | --- | --- |
| `TestDemoHostEnforcementStartupAndPerRequest` | Rejects `fapi.binance.com`, `api.binance.com`, testnet, HTTP, spoofing at startup and per-request | PASS |
| `TestDemoCredentialsOnlyFromTetikDemoEnv` | Rejects missing `TETIK_DEMO_API_KEY`/`SECRET` even when `BINANCE_API_*` set | PASS |
| `TestDemoStartupAccountVerification` | Rejects hedge mode, cross margin, non-`BOTH` positionSide, non-BTCUSDT position/order | PASS |
| `TestDemoEntryLoop_FullFillAndStopConfirmed` | Full journaled sequence + CLI `--confirm-each` + stop readback + exit | PASS |
| `TestDemoEntryLoop_PartialFillProtectImmediatelyCancelRestOnTimeout` | Partial fill protected immediately before maker timeout cancels remainder | PASS |
| `TestDemoEntryLoop_RejectedStopFlattensAndHalts` | Rejected stop triggers reduce-only market flatten and durable halt | PASS |
| `TestDemoEntryLoop_StopTimeoutFlattensAndHalts` | Stop exceeding protection deadline triggers reduce-only flatten and halt | PASS |
| `TestDemoEntryLoop_RestartMidSequence` | Unprotected position places stop first; unknown order cancels and halts | PASS |
| `TestDemoEntryLoop_DuplicateSubmitPrevented` | Retrying same trade/client ID blocked by journal (exchange sees 1 submit) | PASS |
| `TestDemoEntryLoop_HaltDuringPendingEntry` | Halt cancels pending `ent-*`, blocks new entries, leaves `sl-*` stops intact | PASS |
| `TestDemoEntryLoop_ConfirmEachDefaultAndConfigOverride` | `--confirm-each` ON by default; owner reject aborts before submit; Telegram callback works | PASS |
| `TestDemoEntryRefusesMissingCredsAndDisallowedConfirmDisable` | CLI refuses missing `TETIK_DEMO_*` and refuses `--confirm-each=false` without config override | PASS |
| `TestDemoRehearsalOfflineFullTrade` | End-to-end offline rehearsal prints all 11 journal steps | PASS |

---

## DECISIONS.md Summary
1. Used `git merge origin/main` on PR branches instead of rebase+force-push.
2. Re-opened PR #5 as PR #8 onto `main` after #3 deleted `g00/rust-goldens`; retargeted #6/#7 before deleting base branches.
3. Updated `scripts/ci.sh` to gate on ported tests (`-skip TestRustGoldenAbsentRefusals`) while still printing the explicit absent refusal count (`17`).
4. Isolated Phase 2 in `internal/demoloop` with strict `TETIK_DEMO_API_KEY`/`TETIK_DEMO_API_SECRET` credentials and per-request host checks.
5. Enforced `--confirm-each` ON by default for first 10 trades; CLI cannot override without owner setting `[demo]\nconfirm_each = false` in `config/tetik.toml`.
6. Kept `guard.Evidence` fail-closed in `runDemoEntry` pending owner review and `/fapi/v2/balance` wiring.

---

## Needs Owner
1. Review and merge this Phase 2 PR (`feat/demo-entry-loop`).
2. Confirm whether `runDemoEntry` should wire `/fapi/v2/balance` as `guard.Evidence` before the first real demo trade (see `DECISIONS.md` #6).
3. Confirm whether `TelegramConfirmer` should be connected to the existing Telegram operator bot for interactive `/approve` / `/reject` prompts.
4. Set `TETIK_DEMO_API_KEY` and `TETIK_DEMO_API_SECRET` (dedicated Binance Futures demo account, BTCUSDT, isolated, one-way) and seed a sleep session in the ledger (or verify with `bin/tetik doctor --config-only --ledger var/demo-ledger.sqlite`).

---

## Exact Command for the Owner to Start the First Demo Trade

First, run the offline rehearsal (fake exchange, zero network calls):
```bash
./scripts/demo-rehearsal.sh
```

Then, after reviewing/merging Phase 2, wiring demo balance evidence, and setting demo credentials:
```bash
export TETIK_DEMO_API_KEY="<your-demo-api-key>"
export TETIK_DEMO_API_SECRET="<your-demo-api-secret>"
bin/tetik doctor --config-only --ledger var/demo-ledger.sqlite
bin/tetik core --demo-entry \
  --config-dir config \
  --ledger var/demo-ledger.sqlite \
  --confirm-each=true \
  --trade-id demo-001 \
  --side buy \
  --lots 1 \
  --entry 700000 \
  --stop 697000 \
  --leverage 5
```
