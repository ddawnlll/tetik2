# Tetik Go

This repository is a Go rebuild in progress of the Rust Tetik checkout, starting at reference commit `5a5428293081c7f8fe1c827316926e8d243c513a`. Do not replace an existing trading process with this binary. The production signed core, production watchdog and radar execution are disabled. `watchdog --demo` is an experimental reduce-risk path restricted to the Binance demo host and requires `BINANCE_ENV=demo` plus `TETIK_DEMO_API_KEY` and `TETIK_DEMO_API_SECRET`. `core --demo-entry` sends one post-only demo entry that the owner has confirmed and supervises it until it is closed. Both have been tested against a local fake exchange only; no agent may run them against Binance. By default `shadow` observes public BTCUSDT data and can request Trader commentary. Explicit `shadow --paper-tools` enables the guarded paper-only tool subset in `var/shadow-tools-go`. It accepts integer ticks and lots, requires versioned preflight for entries, and never sends a signed exchange request.

## Start here

Read [`AGENTS.md`](AGENTS.md), [`docs/REBUILD.md`](docs/REBUILD.md), and [`docs/SOURCES.md`](docs/SOURCES.md) before changing behavior. Versioned legacy design notes and ADRs live under [`docs/legacy/`](docs/legacy/); they define requirements and historical evidence, not an approved live configuration. Current cutover gates are in [`docs/cutover.md`](docs/cutover.md).

## Build and try it offline

```sh
CGO_ENABLED=0 go build -trimpath -o bin/tetik ./cmd/tetik
bin/tetik --help
bin/tetik doctor --config-only
bin/tetik prompts-check
bin/tetik shadow --scenario same-candle
go test ./...
go vet ./...
go test -race ./...
```

`tetik` is the only executable. It supports command-family subcommands and legacy executable names as symlinks. Native SQLite, TOML and Zstandard are the principal libraries. Runtime configuration and prompts remain editable files, separate from the executable. Keys are supplied through environment variables only. No `.env` is loaded automatically.

`bin/tetik radar live --once --paper --paper-db var/radar/paper-go.sqlite --json` scans public candles and advances a separate simulated book. Pending orders, open positions and risk state survive restarts. Use a Go-owned database, keep its `.lock` file in place, and do not run it against a writable Rust state directory. This command never signs or places exchange orders.

`bin/tetik console --paper-controls var/shadow-tools-go` adds authenticated halt, restart-only resume, and `max_size` to the loopback JSON console. `bin/tetik telegram --paper-controls var/shadow-tools-go` provides the same paper controls plus status and realized paper PnL for one private owner chat. It needs a dedicated `TELEGRAM_BOT_TOKEN` and `TELEGRAM_OWNER_CHAT_ID`. Never share the bot with an existing poller. Without `--paper-controls`, the console stays read-only. `--secrets-dir DIR` separately lets the owner store model and Binance demo API keys from the setup window; see [ADR 0021](docs/adr/0021-console-credential-store.md).

`bin/tetik lessons --db path/to/ledger-backup.sqlite` reads existing Rust or Go lesson rows without changing them. It reports the stored status alongside the status recomputed from evidence. `shadow --paper-tools` publishes a versioned closed-candle dossier and permits current level references in preflight. The dossier marks unavailable inputs rather than reporting them as zero. Model or usage failure stops new paper exposure and leaves candle-based position management running.

Paper-tools exits record fee-inclusive measured outcomes in their isolated ledger. Local operators can create a hypothesis with `lessons create --paper-controls DIR --scope S --text TEXT` and record a reviewed outcome with `lessons reinforce --paper-controls DIR --lesson N --episode N --verdict support|contradict`. Each paper prompt recalls a bounded, deterministic list of supported or core lessons; hypotheses and retired lessons are omitted. No lesson automatically changes strategy, sizing or limits.

`console --db path/to/ledger.sqlite` exposes authenticated, read-only state, system, episode, desk, board, source and learning panels, including episode IDs for owner review. `console --paper-controls DIR` reads those panels from the same isolated ledger that receives owner controls. Unobserved state and system fields are named in each panel's `unavailable` list.

## Layout and safety

| Package | Responsibility |
| --- | --- |
| `cmd/tetik` | Signal cancellation, command dispatch and process exit status |
| `internal/marketdata` | Public archive and historical dataset operations |
| `internal/radar` | Public scans, candidate scoring, replay, paper research and dry-run execution intent generation |
| `internal/ledger`, `internal/replay` | SQLite migrations, Zstandard-backed payloads and deterministic recordings |
| `internal/fixed`, `internal/guard` | Exact money units, admission, rolling UTC loss latch and one-use preflight |
| `internal/signals` | Pure indicators, regime classification and stop-noise checks |
| `internal/execution`, `internal/protection` | Exchange-injected execution and independent protection state machines |
| `internal/binance` | Demo-only REST, independent protection, and an internal maker adapter with durable intent/fill reconciliation |
| `internal/llm`, `internal/runtime` | Bounded chat transport, durable model accounting, shadow observations and offline paper scenarios |
| `internal/operator`, `internal/learning` | Config checks, maintenance, inbox, paper owner controls, lesson recall and reviewed evidence |

The checked-in owner envelope is unchanged. Prices are ticks, quantities are lots, and balances are micro-USDT. The guard denies missing, stale or future observations, persists breaker trips, and does not let a halt block a valid reduction. Protection tests enforce acknowledge-before-cancel and reduce-only fallback. Neither this library nor an offline test establishes exchange behavior.

## Data and deployment boundary

Use an isolated SQLite backup, not an active database, for migration and interoperability testing. Explicit `migrate` and `guard set-opening` commands write the path provided. Never share a writable state directory between implementations. Go shadow defaults to `var/shadow-go`; it uses a separate checkpoint format and refuses a Rust paper checkpoint. A read-only console can serve the shadow snapshot on `/api/shadow`, on loopback, using `KASA_TOKEN`.

The Go replay matched the Rust-generated fixture in both runs of `replay --twice`: 5 events, 5 decisions, net −367 micro-USD and ledger hash `19d84d57752522c699868b76776c714bedfcd173e46cd534dcc71c644ac3749d`. A separate SQLite backup made from the reference ledger validated as schema `0005` and retained all 77 events after the idempotent migration. A year-window coverage report over a read-only backup of the reference archive matched the Rust report after normalizing JSON key order and the invocation timestamp (1,900 recorded cycles, 235 symbols). These checks cover those formats and fixtures, not general runtime parity.

## Parity status and measured metrics

Parity with `ddawnlll/tetik` (`main` `5a54282`) is **not** complete. The full 22-crate parity table (ported / partial / absent, plus the `testdata/rust/` golden fixture proving each ported contract) lives in [`docs/cutover.md`](docs/cutover.md#crate-by-crate-parity-table).

- **Proven against Rust goldens (`testdata/rust/`, PR #3)**: `core` (`Price`/`Qty`, canonical JSON), `guard` (9 allow + all 37 deny clauses), `config` (envelope + cross-file policy bounds), `replay` (`day1`: hash `19d84d57752522c699868b76776c714bedfcd173e46cd534dcc71c644ac3749d`, 5 events, 5 decisions, 4 fills, net `-367` micro-USDT).
- **Absent today**: agent Trader loop wired to the desk, reviewer automation, radar execution, full Kasa, production watchdog ownership, signed demo entry loop.
- **Measured on 6-core Intel Xeon E5-2680 v2 @ 2.80GHz, 11 GiB RAM, Linux 6.12.115+deb13.1-amd64, `go1.27.3`**: cold `CGO_ENABLED=0` build `98.39s` (Rust baseline clean `3m12s`), warm build `0.75s`, cold `GOCACHE` `169 MiB` (`1.7 GiB` with test+race cache), static binary `19.4 MiB` (`20,358,948` bytes), `go test -count=1 ./...` `8.30s`, `go test -race -count=1 ./...` `39.44s`.

`doctor --demo-readiness` checks clock, BTCUSDT filters, position and open-order protection using read-only demo requests, and `doctor --demo-risk` reconstructs UTC opening equity from complete exchange history. `core --demo-reconcile --dir DIR` uses a separate credential-bound local journal and makes signed **GETs only**; it can update the local journal after reconciliation. `core --demo-protect --dir DIR` can cancel a journaled maker order and install reduce-only protection for recovered exposure, but cannot open a position. Use these only with a dedicated demo account and a separate Go directory. The maker-entry adapter is exercised by local fixtures and is not registered with the CLI or model. No fixture result authorizes production use. See [the cutover checklist](docs/cutover.md).
