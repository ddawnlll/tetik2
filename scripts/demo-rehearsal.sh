#!/usr/bin/env bash
set -euo pipefail

# Offline demo rehearsal: runs one full trade (entry -> stop -> exit) with
# --confirm-each against an in-process loopback fake exchange and prints the
# durable SQLite journal. Never contacts Binance demo or live endpoints.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

mkdir -p bin
CGO_ENABLED=0 go build -trimpath -o bin/tetik ./cmd/tetik

if [[ "${DEMO_REHEARSAL_AUTO_CONFIRM:-1}" == "1" ]]; then
  printf 'y\n' | bin/tetik core --demo-rehearsal --config-dir config --confirm-each
else
  bin/tetik core --demo-rehearsal --config-dir config --confirm-each
fi
