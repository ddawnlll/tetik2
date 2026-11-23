# 0012 — Question: live execution for radar plans

- Status: open, owner decision required
- Date: 2026-11-17
- Affects: `crates/core`, `crates/guard`, `config/envelope.toml`,
  `crates/exec/src/guard_source.rs`, `bins/tetik-radar-exec`

## Context

Radar 2.0 discovers opportunities across the USD-M universe. The guard,
ledger and executor were built for BTCUSDT only:

- `core::Price` is a fixed number of 0.10 USDT ticks (`TICKS_PER_USDT = 10`).
- `core::Qty` is a fixed number of 0.001 BTC lots.
- `config/envelope.toml` names BTCUSDT and one-way mode.
- `exec::guard_source::BinanceGuardSource::new` rejects every environment
  except `BinanceEnv::Demo`.
- The 2.0 lane in `docs/TASKS.md` says the radar crate must not import
  `guard`, `ledger` or `exec`.

The first real bridge is therefore deliberately narrow:
`bins/tetik-radar-exec` scans, asks the advisory desk, converts only a
BTCUSDT plan to the existing `GuardedHost` path, and refuses live runtime
configuration. It writes order intents in dry-run mode and can place and
protect a demo order when `TETIK_RADAR_EXECUTE=1` is set.

## Why we cannot just enable live

1. A radar plan for an altcoin cannot be represented by `core::Price` and
   `core::Qty`: the tick and lot sizes differ per symbol, and rounding an
   altcoin price to a BTC tick produces a wrong order.
2. The owner envelope is BTCUSDT-only. Executing a plan outside that scope
   would bypass the owner's explicit instrument limit.
3. The only implemented guard source refuses live. A live source would be a
   second, unreviewed path around the demo-only decision.
4. A live bridge needs explicit approval for real money, key handling,
   reconciliation, and a kill switch that is not the paper book's.

## Options

1. **BTC-only demo bridge (current).** Keep radar plans as discovery input,
   execute only a BTCUSDT plan through Guard in the demo environment. No real
   money. Multi-symbol plans stay advisory.
2. **BTC-only live bridge.** Add a live guard source and a live runtime, keep
   the BTCUSDT envelope, and require an owner double opt-in. This still cannot
   execute most radar plans.
3. **Symbol-scoped execution.** Generalize `Price`/`Qty` to carry the symbol's
   tick and lot size, add per-symbol envelope entries, and give Guard a
   symbol-aware notional/risk check. This is a large change to owner-controlled
   code and needs its own cards and acceptance tests.

## Recommendation

Stay on option 1 until the radar has a forward paper record worth acting on.
If the owner wants option 2 or 3, approve the exact scope and the live
guard-source design first; do not derive it from a radar plan or a config edit.

## Questions for the owner

1. Should the live layer remain BTCUSDT-only for now?
2. If not, approve option 3, including which symbols and the per-symbol
   tick/lot source of truth.
3. Approve a live guard source only if real money is explicitly in scope;
   otherwise the bridge stays demo-only.
