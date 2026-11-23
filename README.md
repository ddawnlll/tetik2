# Tetik2

Go-native rebuild of [Tetik](https://github.com/ddawnlll/tetik), an agentic Binance futures research/trading harness.

**Status: foundation only. No trading capability, no exchange keys, no production database access.** All executable trading modes explicitly refuse to start.

## Start here

1. Read [`AGENTS.md`](AGENTS.md), [`docs/REBUILD.md`](docs/REBUILD.md), and [`docs/SOURCES.md`](docs/SOURCES.md).
2. Consult the versioned legacy design and ADRs under `docs/legacy/`. They describe requirements and historical evidence, **not** an automatically approved live-trading configuration.
3. Implement one small subsystem at a time, starting with deterministic contracts and fixture tests.

## Development

Requires Go 1.23 or newer:

```sh
go test ./...
go test -race ./...
go vet ./...
CGO_ENABLED=0 go build -o bin/tetik ./cmd/tetik
./bin/tetik --help
```

The `core`, `shadow`, `watchdog`, `radar`, `cli`, `radar-exec`, `dataset`, and `archive` modes are placeholders that exit nonzero. They must not be enabled until their specific parity and safety acceptance tests pass.

`internal/core` currently ports BTCUSDT-only fixed-point price and quantity representation. This is **not** a functional port of the trading harness.
