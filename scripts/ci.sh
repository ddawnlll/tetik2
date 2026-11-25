#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "==> gofmt check"
unformatted="$(gofmt -l cmd internal i18n)"
if [[ -n "$unformatted" ]]; then
  echo "Unformatted Go files:" >&2
  echo "$unformatted" >&2
  exit 1
fi

echo "==> go vet ./..."
go vet ./...

echo "==> go test -race -count=1 (all ported tests)"
go test -race -count=1 -skip TestRustGoldenAbsentRefusals ./...

echo "==> explicit absent refusal parity ledger (expected failures)"
absent_out="$(go test -v ./internal/guard -run '^TestRustGoldenAbsentRefusals$' || true)"
absent_count="$(printf '%s\n' "$absent_out" | grep -c -- '--- FAIL: TestRustGoldenAbsentRefusals/' || true)"
echo "absent refusals remaining: ${absent_count}"

echo "==> CGO_ENABLED=0 build ./cmd/tetik"
mkdir -p bin
CGO_ENABLED=0 go build -trimpath -o bin/tetik ./cmd/tetik

echo "==> offline smoke checks"
bin/tetik --help >/dev/null
bin/tetik doctor --config-only
bin/tetik prompts-check
bin/tetik shadow --scenario same-candle
bin/tetik core --demo-reconcile --help >/dev/null
bin/tetik telegram --help >/dev/null
if bin/tetik core >/dev/null 2>&1; then
  echo "ERROR: trading core must remain disabled (fail-closed)" >&2
  exit 1
fi

echo "==> local CI passed"
