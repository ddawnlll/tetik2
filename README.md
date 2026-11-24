# Tetik Go

This repository is a Go rebuild in progress of the Rust Tetik checkout, starting at reference commit `5a5428293081c7f8fe1c827316926e8d243c513a`. Do not replace an existing trading process with this binary. The production signed core, production watchdog and radar execution are disabled. `watchdog --demo` is an experimental reduce-risk path restricted to the Binance demo host and requires `BINANCE_ENV=demo` plus demo credentials. It has been tested against local HTTP fixtures only. By default `shadow` observes public BTCUSDT data and can request Trader commentary. Explicit `shadow --paper-tools` enables the guarded paper-only tool subset in `var/shadow-tools-go`. It accepts integer ticks and lots, requires versioned preflight for entries, and never sends a signed exchange request.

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
| `internal/binance` | Demo-only REST adapter exposing reduce-risk operations, not position opening |
| `internal/llm`, `internal/runtime` | Bounded chat transport, durable model accounting, shadow observations and offline paper scenarios |
| `internal/operator` | Offline config and prompt checks, migration, opening balance administration, X inbox and the read-only shadow status endpoint |

The checked-in owner envelope is unchanged. Prices are ticks, quantities are lots, and balances are micro-USDT. The guard denies missing, stale or future observations, persists breaker trips, and does not let a halt block a valid reduction. Protection tests enforce acknowledge-before-cancel and reduce-only fallback. Neither this library nor an offline test establishes exchange behavior.

## Data and deployment boundary

Use an isolated SQLite backup, not an active database, for migration and interoperability testing. Explicit `migrate` and `guard set-opening` commands write the path provided. Never share a writable state directory between implementations. Go shadow defaults to `var/shadow-go`; it uses a separate checkpoint format and refuses a Rust paper checkpoint. A read-only console can serve the shadow snapshot on `/api/shadow`, on loopback, using `KASA_TOKEN`.

The Go replay matched the Rust-generated fixture in both runs of `replay --twice`: 5 events, 5 decisions, net −367 micro-USD and ledger hash `19d84d57752522c699868b76776c714bedfcd173e46cd534dcc71c644ac3749d`. A separate SQLite backup made from the reference ledger validated as schema `0005` and retained all 77 events after the idempotent migration. A year-window coverage report over a read-only backup of the reference archive matched the Rust report after normalizing JSON key order and the invocation timestamp (1,900 recorded cycles, 235 symbols). These checks cover those formats and fixtures, not general runtime parity.

Parity is not complete. Missing or incomplete areas include signed execution and reconciliation, production watchdog wiring, the full Trader tool set and dossier parity, memory and learning, full Kasa controls, and Telegram. `doctor --config-only` is not exchange readiness. `doctor --demo-readiness` checks the clock, BTCUSDT filters, position and open-order protection with read-only requests to the demo environment. It does not validate credentials for production, permissions, margin assumptions, or signed writes and never reports production readiness. Do not use the original live acceptance result as evidence for this rebuild.
