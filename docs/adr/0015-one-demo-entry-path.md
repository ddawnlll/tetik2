# 0015: One demo entry path

- Status: **decided by the owner on 2026-12-23: path A.** See "Decision".
- Card: #22 (V3-11), part 1
- Date: 2026-12-22
- Compared code: `main` at `6f86618`, PR #9 (`feat/demo-entry-loop`) at `ba1cb5e`

No code changes with this record.

## Decision

The owner decided on 2026-12-23:

1. **Path A.** Keep `internal/execution`, port the parts listed below, and close PR #9
   without merging it.
2. **Credential names:** `TETIK_DEMO_API_KEY` and `TETIK_DEMO_API_SECRET` for all demo
   commands.
3. **Demo account:** a new account with no BTCUSDT trades.
4. **Rejected order:** it stays blocked until the owner clears it with a command.
5. **Amounts below one micro-USDT:** round them against the account, do not refuse
   them (owner, 2026-12-23). This applies to `internal/binance/guard_source.go`.

Part 2 starts after #12, #13, #14 and #20 are merged. Agents send nothing to Binance.
The rest of this record is the comparison on which the decision was based.

## The question

There are two unfinished ways to open a position on the Binance demo account.
Two order paths for one account are a safety risk. Which one do we keep?

- **Path A, on `main`:** `internal/execution.Executor` with the adapter
  `internal/binance.DemoExecution`. No command calls `execution.New`; only a test does.
- **Path B, PR #9:** `internal/demoloop.Loop` with its own exchange client and
  journal. It adds the commands `core --demo-entry` and `core --demo-rehearsal`.

## Recommendation

**Keep path A. Port the good parts of path B. Close PR #9 without merging it.**

- **Both paths can leave a filled position without a stop.** Path A does so when the
  account reading fails, is late or does not match after a fill (gap 7). Path B does so
  in problems 1 to 4. This is not a reason to prefer path A.
- Only the separate `watchdog --demo` covers such a position. It must be running, and
  it waits 5 seconds. It watches the account, so it can help either path.
- Path A is still the better base, for a different reason: after a failure it knows that
  it does not know. It returns an error, halts, and keeps the intent active, so no
  second entry is sent. Path B can record a wrong result (`ABORTED`, `FLATTENED`) and in
  some cases accept another entry (problems 5, 6 and 11).
- Path A also has real balance evidence, and it checks fills against the position.
  Path B would need all of this added.
- Path B is closer to a usable command, and it tries a flatten when the stop fails.
- Path A is not ready. It has no command, no supervision loop and seven known gaps.
  Gap 7 is the most serious. Part 2 must close it before any demo trade.

## Comparison

"Better" means safer in the code as it is today.

| Topic | Path A (`main`) | Path B (PR #9) | Better |
| --- | --- | --- | --- |
| Guard evidence | Real code exists: `Demo.Balance`, `Demo.Reconstruct` (`binance/guard_source.go`). Before sending, `checkEntryAccount` and `checkMakerQuote` (`binance/account.go`) check permission, margin, a flat account and a fresh quote. `SubmitPostOnly` checks leverage. No `StateSource` exists yet. | `runDemoEntry` (`runtime/demo_entry.go`) passes `nil` evidence, so entry is always denied. It also invents the market price from the `--entry` flag and uses a fixed ATR of 1000 ticks. Leverage, margin and quote are not checked. But `Client.VerifyAccount` checks one-way mode, isolated margin, and that no other symbol has a position **or an open order**. Path A does not check open orders in other symbols. | A, except other-symbol orders |
| Guard size limit | `Executor.Enter` ignores `Verdict.Qty`. With `EnableConditionGate` on, it sends the full size in condition Medium, not half. **Bug.** | `Loop.Enter` uses the reduced size. | B |
| Crash recovery | The intent is saved before sending (`entryJournal.stage`). `DemoExecution.recover` compares order, position and fills. `ProtectRecovered` cancels the resting order, then sets the stop. | Every step is logged, and the halt survives a restart. But `reconcileLocked` ignores a known order that is still resting. | A |
| One writer | File lock, one active intent enforced by the database, journal tied to the credential (`openEntryJournal`). The lock is per `--dir`, so two directories allow two writers. | Mutex inside one process only. `ReserveTrade` checks, then inserts. Two processes could both pass. | A |
| Partial fill | `protectFill` cancels the rest, rereads the position, then protects the real size. If that reading fails, is late or does not match, it halts and sends **no stop and no close** (gap 7). | Protects the filled part first, from the order report. Then waits for more fills until the maker timeout. Never checks the real position size. | Mixed: A for the size, B for acting without a second reading |
| Resting order, later fill | `Enter` returns while the order rests. Nothing polls it and nothing applies a timeout. `ProtectFill` has no caller. | `manageEntryLifecycleLocked` polls and applies the maker timeout. | B |
| Unknown order result | `LookupEntry` treats "not found" as unknown. The gate halts and the intent blocks new entries, also after a restart. | "Not found" (code -2013) means "never sent". The trade becomes `ABORTED`, with no halt. It does halt when the lookup itself fails (`entry_submit_ambiguous`). | A |
| Stop confirmation | `Demo.PlaceTrigger` rereads the stop and needs an exact match, including mark price. `protection.Ensure` tries twice, then closes. But it returns early, with no stop, if its first account reading fails or the position changed. | `Client.PlaceStopMarket` also rereads the stop, but does not check the mark-price setting. One try, then flatten. | A for the check, B for trying to flatten after any stop error |
| Failed emergency close | `Ensure` returns the error and the intent stays active. | The error is dropped and the trade is saved as `FLATTENED`. | A |
| Take-profit | Placed by `Ensure`, but a failure is ignored. | Never placed. `Order.Target` is only checked. | A |
| Host check | Fixed in `NewDemo`, redirects refused. Not checked again per request. | `ValidateDemoEndpoint` runs at startup and on every request. | B |
| Owner confirmation | None. | On by default. | B |
| Credential names | `BINANCE_API_KEY`, `BINANCE_API_SECRET`, plus `BINANCE_ENV=demo`. A live key could use the same names. | `TETIK_DEMO_API_KEY`, `TETIK_DEMO_API_SECRET`. No fallback. | B |

If PR #9 were merged as it is, `--demo-entry` would use one set of credentials, and
`watchdog --demo`, `--demo-reconcile` and `--demo-protect` would use another.
`--demo-reconcile` and `--demo-protect` would also use a different order journal, so
`Recover` would reject path B's orders and positions as unexpected. The watchdog has no
order journal, only an alarm log.

### Size and tests

Counted with `wc -l` and `grep -cE '^func Test'`.

| | Path A | Path B |
| --- | --- | --- |
| Code | 1,792 lines (`execution`, `binance`, `protection`) | 1,917 lines (`demoloop` without the fake, `config/demo.go`, `runtime/demo_entry.go`) |
| Fake exchange | Small fakes inside tests | 423 lines, compiled into the program |
| Test code | 682 lines | 552 lines |
| Test functions | 11 (execution 1, binance 8, protection 2) | 13 (demoloop 11, runtime 2) |
| Result, offline | All pass | All pass |

Path A's code also serves the watchdog, `doctor` and recovery commands. It stays in part
even if path B wins. PR #9 adds 3,063 lines in 12 files.

Path B tests the entry flow better. It covers a full fill, partial fill, rejected stop,
stop timeout, duplicate and halt. Path A never tests `Executor` together with
`DemoExecution`, and has no test for `Executor.Halt`.

## Problems in path B

I reproduced each of these with a temporary test against PR #9's local fake exchange.
The tests are not committed.

| # | What happens | Where |
| --- | --- | --- |
| 1 | The entry fills, then the owner halts before the next poll. `Enter` returns and the position has **no stop**. | `manageEntryLifecycleLocked` checks the halt before it protects a fill |
| 2 | The program is stopped around a fill, and the position stays **without a stop**. Usually the function returns before it protects: with `ctx.Err()`, or because `Journal.Halted` reports a halt when its read fails. If the stop is already being placed, stop and flatten are both tried with the cancelled context and fail. | `manageEntryLifecycleLocked` |
| 3 | The stop is rejected and the flatten also fails. The trade is saved as `FLATTENED`, but the position is **open without a stop**. The loop halts, but its error says "flattened and halted". | same function, ignored error |
| 4 | At restart there is an unknown order and a position without a stop. It cancels the order and exits. The position **stays without a stop until the next start**. | `reconcileLocked` |
| 5 | The cancel fails at the maker timeout. The trade becomes `ABORTED` with no error, the order stays live, and a second entry is accepted. | `manageEntryLifecycleLocked` |
| 6 | The send fails and the lookup says "not found". No halt, and a second entry is accepted. | `Loop.Enter` |
| 7 | After a restart, a resting entry order is neither cancelled nor watched. | `reconcileLocked` |
| 8 | `Halt` waits while the confirmation prompt is open. After "yes", the order is still sent. | `Loop.Enter` holds the lock |
| 9 | The account is at 20x and the order says 5x. The entry is accepted. | `VerifyAccount` reads leverage but does not compare it |
| 10 | A network error text contains the signed URL with its signature. | `Client.signed` |
| 11 | At start there is a position that the journal does not know. It gets a stop, and then a **new entry is accepted on top of it**. | `reconcileLocked`; `Loop.Enter` never checks for an open position |

From reading the code: the guard check also runs before the prompt and is not repeated.
A slow answer can therefore send an order based on old data.

### Where PR #9's documents do not match its code

| Claim | Code |
| --- | --- |
| `STATUS.md`: every step is saved before the next one runs | `loop.go` ignores the result of 26 journal writes, including fills and stops. |
| `STATUS.md`: a position without a stop is protected first at restart | Not when an unknown order exists (problem 4). |
| `STATUS.md`: a failed stop flattens "immediately" | A failed flatten is still recorded as done (problem 3). |
| `STATUS.md`: a partial fill cancels the rest at timeout | A failed cancel is ignored (problem 5). |
| `DECISIONS.md` #6: entry works once balance evidence is connected | No. `runDemoEntry` also passes an empty account, so the guard denies with `policy_daily_loss`. The invented price and ATR are not mentioned. |
| Test table: `RestartMidSequence` | It starts with an empty journal. It never restarts an active trade. |
| Confirmation counts the first 10 completed trades | `RecordExit` does the counting, but only the rehearsal and tests call it. With `--demo-entry` the count stays 0, so confirmation stays on. |

These claims are correct: credential isolation, the per-request host check, the durable
halt, duplicate protection, and that real balance evidence is missing.

## Problems in path A that part 2 must fix

Gaps 1, 3, 4, 5 and 7 were reproduced offline. Gap 5 is also in `TestDemoRestartsWithUncertainEntry`.

1. **Medium size is ignored** when `EnableConditionGate` is on. `Executor.Enter` must send `Verdict.Qty` when it is set.
2. **No supervision.** Something must poll the order, apply the maker timeout, protect
   later fills and follow the trade until it is flat.
3. **A leftover stop or target blocks recovery.** On a flat account, `recover` returns
   "demo conditional orders remain on a flat account". No code cancels them.
4. **Old trades block a new journal.** Any earlier BTCUSDT fill gives "unowned demo
   fill". Today path A needs a demo account with no BTCUSDT trade history.
5. **A rejected order blocks for good.** If the exchange never stored the order, the
   intent stays active and no command can clear it.
6. **The halt is too broad and too short.** A refusal before sending, such as a stale
   quote, halts the gate as "outcome unknown". But a halt is lost at restart.
7. **A fill can stay without a stop.** Three functions give up without sending a stop or
   a close:
   - `Executor.protectFill`, when the account reading fails, does not show the fill yet,
     or shows another direction, size or leverage.
   - `protection.Ensure`, when its first reading fails or the position changed.
   - `DemoExecution.ProtectRecovered`, when `recover` returns an error.

   Today only the watchdog covers this. Part 2 must retry the reading for a short, fixed
   time, then protect the real position or close it reduce-only. It must stay halted, and
   it must never record success without proof.

## What to port from path B

1. `ValidateDemoEndpoint`, called on every signed and public request.
2. The names `TETIK_DEMO_API_KEY` and `TETIK_DEMO_API_SECRET`, for **all** demo commands.
3. `DeterministicClientID`, so a retry reuses the same order ID.
4. Use of the size reduced by the guard.
5. The poll loop and maker timeout, rewritten to fix problems 1, 2, 5 and 7.
6. The durable halt and the completed-trade count, stored in path A's journal. Nothing in
   PR #9 can clear its halt, so part 2 also needs a command for the owner to clear it.
7. `Confirmer` and `CLIConfirmer`, without holding the lock. After "yes", check the halt,
   guard, quote and preflight again.
8. The step log, in path A's journal. An error before sending must stop the entry. An
   error after a fill must halt, but must never delay the stop.
9. `FakeExchange`, as test code only, with the missing endpoints and fields added.
10. The test scenarios, using the test names in #22.
11. From `Client.VerifyAccount`: refuse entry when another symbol has an open order.

Do not port: `demoloop.Client`, `demoloop.Journal`, `reconcileLocked`, `TelegramConfirmer`,
the invented market data, or the tables that PR #9 adds to the main ledger.

## Files for part 2 (if the owner chooses path A)

| File | Change |
| --- | --- |
| `internal/execution/execution.go`, `execution_test.go` | Reduced size; separate "not sent" from "unknown"; retry, then protect or close (gap 7) |
| `internal/protection/protection.go`, `protection_test.go` | `Ensure` retries its first reading and handles a changed position (gap 7) |
| `internal/binance/demo.go`, `demo_test.go` | Host check, credential names, loopback option for tests |
| `internal/binance/readiness.go`, `readiness_test.go` | Host check on public requests; credential names in tests |
| `internal/binance/entry.go`, `entry_test.go` | "Not sent" error; rejected orders; open orders in other symbols |
| `internal/binance/journal.go`, `journal_test.go` | Halt, trade count, step log, leftover orders, starting fill position, protection when `recover` fails |
| `internal/binance/fills_test.go` | Credential names |
| `internal/config/demo.go`, `demo_test.go` (new) | Load the keys below |
| `config/tetik.toml` | `[demo]` table only |
| `internal/runtime/demo_entry.go`, `demo_entry_test.go` (new) | The one command `core --demo-entry`, its state source, supervision and confirmation |
| `internal/runtime/demo_fake_test.go` (new) | Fake exchange, test-only |
| `internal/runtime/run.go` | Register the command and the owner command that clears a halt; one journal directory for all demo commands |
| `internal/runtime/watchdog_test.go`, `cmd/tetik/main_test.go` | Credential names |
| `README.md`, `docs/cutover.md`, `docs/REBUILD.md` | Describe the result |

**Added on 2026-12-23, during part 2:** `internal/binance/account.go` (rounds the available
balance down to whole micro-USDT), `internal/binance/fills.go` (eight decimals),
`internal/binance/guard_source.go` (rounds wallet, unrealized profit and income against
the account) and the credential names in `internal/binance/guard_source_test.go`.

**Delete:** nothing on `main`, because path B was never merged. Close PR #9 unmerged.
Its `internal/demoloop/`, `scripts/demo-rehearsal.sh`, `STATUS.md` and `DECISIONS.md` do
not enter `main`. Part 3 adds `internal/runtime/heartbeat.go` and its test, as #22 says.

**If the owner chooses path B instead:** part 2 deletes `internal/execution/` and, in
`internal/binance/`, `entry.go`, `journal.go`, `account.go`, `fills.go` and their tests.
`equalsUnits` must move first, because `guard_source.go` uses it. `--demo-reconcile` and
`--demo-protect` must be removed or rebuilt, with their checks in `scripts/ci.sh` and
`cmd/tetik/main_test.go`. All eleven problems above must be fixed, and the client must gain
balance, margin and quote checks. That would need a new file list.

## Config keys

| Key in `config/tetik.toml` | Today | Proposed use |
| --- | --- | --- |
| `[runtime] env` | `"demo"` | Must be `demo` |
| `[exec] maker_timeout_s` | `20`, not read by Go on `main` | Cancel a resting entry after this time |
| `[exec] post_only_entries` | `true`, not read | Refuse to start unless `true` |
| `[exec] maker_fallback` | `"cancel"`, not read | Refuse to start unless `cancel` |
| `[timeouts] stop_after_fill_s` | `5`, not read | Refuse to start unless `5`; `protection.Ensure` has a fixed 5 s limit |
| `[fees]`, `[condition]`, `[tilt]` | Read by `LoadGuardRuntime` | Unchanged |
| `[demo] confirm_first_trades` | New | `10`. A lower value is refused |
| `[demo] poll_ms` | New | `500`. Time between supervision cycles |

PR #9's key `[demo] confirm_each = false` is not kept. It turns confirmation off from the
first trade, but #22 requires it for each of the first 10.

## Credential environment names

| Name | Use |
| --- | --- |
| `TETIK_DEMO_API_KEY` | Demo key, for every demo command |
| `TETIK_DEMO_API_SECRET` | Demo secret, for every demo command |
| `BINANCE_ENV` | Must be `demo`. Not a secret. Kept as a second safety switch |

Demo commands would stop reading `BINANCE_API_KEY` and `BINANCE_API_SECRET`, with no
fallback. The owner must rename the variables where the demo watchdog runs. The shadow
process must never receive either pair.

## Choices for the owner

Answered on 2026-12-23, see "Decision". The questions were:

1. **Which path?**
   - **A (recommended):** keep `internal/execution`, port the list above, close PR #9.
   - **B:** keep `internal/demoloop`, fix its problems, delete path A's entry code.
   - **C:** neither for now. Demo entry stays disabled and parts 2 and 3 wait.
2. **Credential names?** `TETIK_DEMO_*` for all demo commands (recommended), or keep `BINANCE_*`.
3. **Demo account?** A new account with no BTCUSDT trades (recommended, simplest), or
   allow a one-time start point after the old trades on a flat account.
4. **An order the exchange rejected?** Stay blocked until the owner clears it with a
   command (recommended), or clear it automatically for a reviewed list of error codes.

Part 2 also waits for #12, #13, #14 and #20.

## Not verified

- Nothing was sent to a Binance host. Real demo behavior is unknown: the error codes for
  rejected post-only orders, how soon a new order can be looked up, and whether leftover
  stops and targets are cancelled automatically when a position closes.
- Passing tests on a local fake exchange do not prove that either path is safe on the
  real demo exchange. The checks in `docs/cutover.md` still apply.
