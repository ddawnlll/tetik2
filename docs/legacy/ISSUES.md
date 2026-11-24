# Tetik — all implementation issues

Generated from `scripts/issues_data.py` by `scripts/render.py render`. Design source: `docs/DESIGN.md` (v1.5.1). UI reference: `docs/demo/kasa.html`.

**Lanes.** `critical` = written by the coordinator model (gpt-6.1-sol), reviewed and merged by the owner; these cards define interfaces or move money. `swarm` = written by implementor models (deepseek-v4.1-flash) in parallel; an objective test decides. Max 3-4 swarm agents at once. In idle time, give independent swarm cards that own their own crate to at most 2 workers.

**Order.** Take the first open card whose dependencies are closed. T01-T35 is the path to live (M0-M5). T36-T45 run in parallel after that. T41 may start right after T05 so the source archive fills early.

**Budget.** Implementor agents must not use the trading OpenCode Go key. Use a separate key.

| Card | Title | Lane | Milestone | Blocked by |
| --- | --- | --- | --- | --- |
| T01 | Workspace skeleton, CI, AGENTS.md, justfile | critical | M0 | — |
| T02 | core: Price, Qty, time, ids | critical | M0 | T01 |
| T03 | core: Clock, retry, canonical JSON, Event | critical | M0 | T02 |
| T04 | config: load and validate every config file | critical | M0 | T03 |
| T05 | ledger: SQLite, migrations 0001-0004 | critical | M0 | T04 |
| T05A | Interface freeze: all public signatures and failing tests for swarm cards | critical | M0 | T05 |
| T06 | feed: Binance market WebSocket streams with reconnect | swarm | M1 | T05A |
| T07 | feed: REST gap fill and kline store | swarm | M1 | T06 |
| T08 | feed: account user stream | swarm | M1 | T06 |
| T09 | signals: indicators with golden tests | swarm | M1 | T05A |
| T10 | signals: SMC/ICT detectors | swarm | M1 | T09 |
| T11 | signals: regime, timeframe matrix, stop_check | swarm | M1 | T10 |
| T12 | signals: setup compiler and trigger engine | swarm | M1 | T11 |
| T13 | signals: analysis dossier and scorecard | swarm | M1 | T12 |
| T14 | chart: deterministic four-panel annotated PNG | swarm | M1 | T13 |
| T15 | replay: recorder | swarm | M1 | T07 |
| T16 | exec: HMAC signer, REST and WebSocket API client | critical | M2 | T05A |
| T17 | exec: orders, algo orders, protection | critical | M2 | T16, T08 |
| T18 | exec: reconciliation and simulated exchange | critical | M2 | T17 |
| T19 | guard: envelope, policy, check, circuit breaker | critical | M2 | T04 |
| T20 | guard: condition score, tilt protection, directives | critical | M2 | T19 |
| T21 | exec: doctor live gate and watchdog binary | critical | M2 | T17 |
| T22 | llm: OpenAI-compatible client, usage, concurrency probe | critical | M3 | T05A |
| T23 | llm: budget guard with three rolling windows | critical | M3 | T22 |
| T24 | agent: prompt loader, schemas, prompts-check | swarm | M3 | T22 |
| T25 | agent: continuous thread, wake and heartbeat messages | critical | M3 | T24, T13 |
| T26 | agent: perception and compute tools, sandbox | swarm | M3 | T25 |
| T27 | agent: action, attention and preflight tools | critical | M3 | T26, T20, T18 |
| T28 | agent: run loop, interrupts, state_version | critical | M3 | T27 |
| T29 | agent: compaction | critical | M3 | T28 |
| T30 | desk: convene, roles, board, level check | critical | M3 | T28, T14 |
| T31 | memory: engine trait, shodh adapter, null engine, recall block | swarm | M4 | T28 |
| T32 | ledger+memory: episodes, reviewer postmortem, lessons | swarm | M4 | T31, T30 |
| T33 | console: API, SSE, auth, Telegram bot | swarm | M5 | T28 |
| T34 | web: Kasa v1 (Agent, Masa, Pozisyon, halt) | swarm | M5 | T33 |
| T35 | deploy: systemd, runbook, 48h demo gate, live switch | critical | M5 | T21, T34, T32 |
| T36 | replay: deterministic player and fill simulator | swarm | M6 | T15, T28 |
| T37 | replay: gym, backtest, reports, field scenarios | swarm | M6 | T36 |
| T38 | desk: score model, calibration, vision exam | swarm | M6 | T37, T30 |
| T39 | learn: champion and challenger arms, experiments | swarm | M8 | T37 |
| T40 | learn: error library, routine, capital ladder | swarm | M8 | T39 |
| T41 | sources: Telegram reader, X inbox, archive, x-ingest sidecar | swarm | M9 | T05 |
| T42 | sources: classify, extract, labeling CLI | swarm | M9 | T41, T22 |
| T43 | sources: audit, scorecard, methods, news, anomaly | swarm | M9 | T42, T37 |
| T44 | desk: Source and News analysts, source tools | critical | M9 | T43, T30 |
| T45 | web: Kasa full (Kaynaklar, Öğrenme, Sistem) | swarm | M7 | T44, T40 |
| T46 | preflight: fee-to-risk gate and break-even with fees | critical | M3 | T27, T28 |
| T47 | exec: maker first (post-only entry and maker TP) | swarm | M3 | T46 |
| T48 | stop reflex: a fill without a stop is closed by the watchdog | critical | M3 | T27 |
| T49 | exec: idempotent exchange errors (-4046) and startup reconcile | swarm | M3 | T27 |
| T50 | cost KPI and candidate features (RSI, 1s momentum, EMA slope) | swarm | M6 | T33, T36 |

---

## [T01] Workspace skeleton, CI, AGENTS.md, justfile

Labels: `task`, `critical`, `area/infra`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T01  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M0 · Skeleton  
**Area:** `area/infra`  
**Blocked by:** none

### Why
Every later card compiles into this workspace and is judged by this CI. Lints and deny rules set here are the only automatic reviewer the swarm has.

### Read first
- docs/DESIGN.md → "Uygulama el kitabı: kod ajanları için"
- docs/DESIGN.md → "AGENTS.md"
- docs/DESIGN.md → "Repo ağacı"
- docs/DESIGN.md → "Crate bağımlılık kuralları"
- docs/DESIGN.md → "Altyapı: Rust"
- `AGENTS.md`

### Files
- `Cargo.toml`
- `rust-toolchain.toml`
- `deny.toml`
- `justfile`
- `.env.example`
- `.gitignore`
- `AGENTS.md`
- `README.md`
- `.github/workflows/ci.yml`
- `.github/CODEOWNERS`
- `.github/ISSUE_TEMPLATE/task.yml`
- `docs/DESIGN.md`
- `docs/TASKS.md`
- `docs/adr/0000-template.md`
- `docs/demo/kasa.html`
- `i18n/tr.toml`
- `crates/*/Cargo.toml and crates/*/src/lib.rs (empty, one per crate in the tree)`
- `bins/*/Cargo.toml and bins/*/src/main.rs (empty)`
- `xtask/ (dependency-direction check)`

### Interfaces
```rust
// none yet; lib.rs files contain only `#![forbid(unsafe_code)]` and a module doc comment
```

### Steps
1. Create the workspace with every crate and bin from the repo tree, empty.
2. Workspace lints: clippy::unwrap_used, clippy::expect_used, clippy::float_arithmetic = warn (allowed per-module in signals/indicators and stats), unsafe_code = forbid.
3. deny.toml: allow MIT, Apache-2.0, BSD-2/3, ISC, Unicode-DFS, Zlib; deny unknown registries; advisories = deny.
4. justfile recipes: check (fmt --check, clippy -D warnings, deny check, xtask deps), test, run, replay, gym, doctor, label.
5. xtask deps: parse `cargo metadata` and fail if any edge violates the table in "Crate bağımlılık kuralları".
6. CODEOWNERS: owner on config/envelope.toml, crates/guard/**, tests/safety/**, AGENTS.md, docs/DESIGN.md.
7. Copy AGENTS.md text verbatim from the design doc. Export the design doc to docs/DESIGN.md. Copy the demo to docs/demo/kasa.html.
8. CI: run `just check` and `just test` on push and PR; cache cargo.

### Tests to write
- xtask test: a fake metadata with a forbidden edge (signals -> ledger) fails.

### Done when
```shell
just check   # exit 0
just test    # exit 0
cargo run -p xtask -- deps   # prints: dependency graph OK (17 crates)
```
Paste the real output in the PR description.

### Out of scope
- Any real logic.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T02] core: Price, Qty, time, ids

Labels: `task`, `critical`, `area/core`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T02  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M0 · Skeleton  
**Area:** `area/core`  
**Blocked by:** T01

### Why
Integer ticks and lots remove a whole class of money bugs. Every crate depends on these types, so they must be right and frozen early.

### Read first
- docs/DESIGN.md → "Bilimsel doğruluk"
- docs/DESIGN.md → "Arayüz sözleşmeleri"
- docs/DESIGN.md → "Önce rakamlar"
- `AGENTS.md`

### Files
- `crates/core/src/price.rs`
- `crates/core/src/qty.rs`
- `crates/core/src/time.rs`
- `crates/core/src/ids.rs`
- `crates/core/src/lib.rs`

### Interfaces
```rust
pub struct Price(i64);            // ticks of 0.10 USDT
pub struct Qty(i64);              // lots of 0.001 BTC
impl Price { pub fn from_str_exact(s:&str)->Result<Self,CoreError>; pub fn to_decimal_string(&self)->String;
             pub fn ticks(&self)->i64; pub fn round_to_tick(raw:f64, mode:Round)->Self; }
impl Qty   { pub fn floor_from_btc(btc:f64)->Self; pub fn lots(&self)->i64; }
pub fn notional_micro_usdt(p:Price, q:Qty)->i64;
pub struct Timestamp(i64);        // ms since epoch UTC
pub struct EpisodeId(u64); pub struct ClientOrderId(String); // prefixes ent-, sl-, tp-
```

### Config keys
- `tick size and lot size are compile-time constants for BTCUSDT here, plus a runtime check against exchangeInfo in T16`

### Steps
1. Implement types with serde as decimal strings, never as JSON floats.
2. Rounding modes: Down, Up, Nearest. Quantity always floors.
3. ClientOrderId generator: prefix + episode id + short random suffix, max 36 chars (Binance limit).

### Tests to write
- proptest: from_str_exact(to_decimal_string(p)) == p for 10,000 cases.
- proptest: floor_from_btc never exceeds the input.
- notional_micro_usdt has no overflow for prices up to 10,000,000 USDT and qty up to 1,000 BTC.

### Done when
```shell
cargo test -p core   # all pass, proptest cases >= 10000
```
Paste the real output in the PR description.

### Out of scope
- Clock, events (T03).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T03] core: Clock, retry, canonical JSON, Event

Labels: `task`, `critical`, `area/core`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T03  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M0 · Skeleton  
**Area:** `area/core`  
**Blocked by:** T02

### Why
Deterministic replay and a stable LLM prefix cache both depend on these three pieces. A non-canonical JSON byte breaks the cache every minute.

### Read first
- docs/DESIGN.md → "Harness loop'u"
- docs/DESIGN.md → "Arayüz sözleşmeleri"
- docs/DESIGN.md → "Bilimsel doğruluk"
- `AGENTS.md`

### Files
- `crates/core/src/clock.rs`
- `crates/core/src/retry.rs`
- `crates/core/src/canonical_json.rs`
- `crates/core/src/event.rs`
- `crates/core/src/error.rs`
- `crates/core/src/lib.rs`

### Interfaces
```rust
pub trait Clock: Send + Sync { fn now(&self) -> Timestamp; }
pub struct WallClock; pub struct ReplayClock { /* advanced by the player */ }
pub enum Event { Market(MarketEvent), Account(AccountEvent), Trigger{setup_id:SetupId, snapshot:SnapshotId},
  Alarm(AlarmId), Regime(RegimeChange), Human(HumanCommand), Source(SourceEvent), DeskResult(DeskId), Heartbeat(Timestamp), Poll }
pub fn to_canonical_json<T: Serialize>(v:&T) -> String;   // sorted keys, no spaces, decimals as strings
pub struct RetryPolicy { pub attempts:u32, pub base_ms:u64, pub max_ms:u64, pub jitter:bool }
pub async fn retry<F,T,E>(p:&RetryPolicy, f:F) -> Result<T,E>
```

### Config keys
- `[retry] defaults in config/tetik.toml (added in T04)`

### Steps
1. Only clock.rs may call SystemTime/Instant. Add a clippy disallowed-methods entry for the rest of the workspace.
2. Event gains Source, DeskResult, Heartbeat variants (v1.5 additions).
3. Canonical JSON: sort object keys recursively; reject NaN.

### Tests to write
- Same struct with fields inserted in two orders -> identical bytes.
- ReplayClock advances only when told.
- retry gives up after N attempts and honours max_ms.

### Done when
```shell
cargo test -p core
grep -R "SystemTime::now\|Instant::now" crates bins | grep -v core/src/clock.rs   # no output
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T04] config: load and validate every config file

Labels: `task`, `critical`, `area/config`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T04  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M0 · Skeleton  
**Area:** `area/config`  
**Blocked by:** T03

### Why
All numbers live in config. A typo must stop the process at start, not at 03:00 with an open position.

### Read first
- docs/DESIGN.md → "Ayar dosyaları"
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- docs/DESIGN.md → "Sağlayıcı: OpenCode Go ve bütçe"
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Sistem view → 'Talimatlar' and 'Rol başına model' show the values this crate loads.

### Files
- `crates/config/src/*.rs`
- `config/envelope.toml`
- `config/tetik.toml`
- `config/models.toml`
- `config/setups.toml`
- `config/sources.toml`
- `config/risk_policy.seed.toml`
- `bins/tetik-cli/src/main.rs (doctor --config-only subcommand only)`

### Interfaces
```rust
pub struct Config { pub envelope:Envelope, pub runtime:Runtime, pub models:Models, pub setups:Setups, pub sources:Sources }
pub fn load(dir:&Path) -> Result<Config, ConfigError>;   // error carries file and line
pub struct Directives { pub max_sleep:Option<Duration>, pub no_trade_windows:Vec<Window>, pub max_size:Option<Qty> }
pub fn load_directives(path:&Path) -> Result<Directives, ConfigError>;
```

### Config keys
- `all keys shown in "Ayar dosyaları" plus [regime], [stop], [retry], [desk], [gym], [budget]`

### Steps
1. Copy the TOML examples from the doc as the shipped defaults. Add [regime] and [stop] sections: range_max_atr=3.0, efficiency_ratio_max=0.3, edge_zone=0.20, stop_floor_atr15=1.2, noise_red_above=0.40.
2. Validate ranges (e.g. 0 < breaker <= 0.5, leverage <= 20, compact_at < context_window).
3. Envelope file is parsed into a type with no setters.

### Tests to write
- Each shipped file loads.
- A broken file reports 'models.toml:14: compact_at must be < context_window'.

### Done when
```shell
cargo run -p tetik-cli -- doctor --config-only   # prints: config OK (6 files)
```
Paste the real output in the PR description.

### Out of scope
- Live key checks (T21).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T05] ledger: SQLite, migrations 0001-0004

Labels: `task`, `critical`, `area/ledger`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T05  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M0 · Skeleton  
**Area:** `area/ledger`  
**Blocked by:** T04

### Why
The ledger is the single source of truth; every metric in Kasa and every learning step reads it. A schema mistake here spreads everywhere.

### Read first
- docs/DESIGN.md → "Veritabanı şeması"
- docs/DESIGN.md → "Bileşenler"
- docs/DESIGN.md → "Bellek: Memory"
- docs/DESIGN.md → "Bilimsel doğruluk"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- All panels in the demo are views over these tables; check that each number shown has a column to come from.

### Files
- `crates/ledger/src/lib.rs`
- `crates/ledger/src/db.rs`
- `crates/ledger/src/events.rs`
- `crates/ledger/src/usage.rs`
- `crates/ledger/src/migrations/0001_init.sql`
- `crates/ledger/src/migrations/0002_desk.sql`
- `crates/ledger/src/migrations/0003_sources.sql`
- `crates/ledger/src/migrations/0004_learn.sql`
- `bins/tetik-cli/src/main.rs (migrate subcommand only)`

### Interfaces
```rust
pub struct Ledger { /* rusqlite WAL, one writer task */ }
impl Ledger { pub fn open(path:&Path)->Result<Self>; pub async fn append_event(&self, e:&Event)->Result<i64>;
  pub async fn record_llm_step(&self, s:&LlmStepRow)->Result<()>; pub fn reader(&self)->LedgerReader; }
```

### Config keys
- `runtime.ledger_path`

### Steps
1. SQL exactly as in "Veritabanı şeması". Money in micro-USDT integers.
2. Single writer task with an mpsc channel; readers use separate connections.
3. events.payload is zstd(canonical JSON).

### Tests to write
- Migrate empty db -> all tables exist.
- Append 100k events < 2 s on a laptop.
- Round-trip an event byte-exact.

### Done when
```shell
cargo run -p tetik-cli -- migrate --db /tmp/t.sqlite   # prints: migrated to 0004
cargo test -p ledger
```
Paste the real output in the PR description.

### Out of scope
- Episodes logic (T32).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T05A] Interface freeze: all public signatures and failing tests for swarm cards

Labels: `task`, `critical`, `area/infra`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T05A  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M0 · Skeleton  
**Area:** `area/infra`  
**Blocked by:** T05

### Why
The swarm can only work in parallel if every crate boundary is fixed first. This card writes signatures with todo!() bodies and the tests that swarm cards must make pass.

### Read first
- docs/DESIGN.md → "Arayüz sözleşmeleri"
- docs/DESIGN.md → "Araçlar: son liste"
- docs/DESIGN.md → "Analiz masası"
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- docs/DESIGN.md → "Saha dersleri: ilk gözetimsiz çalışma"
- docs/DESIGN.md → "Saha senaryoları: 13 Kasım'ın iki işlemi"
- `AGENTS.md`

### Files
- `every crate's lib.rs and module files listed in the repo tree, signatures only with `todo!()` bodies`
- `tests/golden/README.md`
- `tests/charts/README.md`
- `tests/scenarios/field-2026-11-13/entry_1.toml`
- `tests/scenarios/field-2026-11-13/entry_2.toml`
- `tests/scenarios/field-2026-11-13/wake_cadence.toml`
- `per-crate tests/*.rs marked #[ignore = "Txx"] for each swarm card`

### Interfaces
```rust
Every `pub` item named in the Interfaces field of T06–T45.
```

### Steps
1. Write signatures for all crates in dependency order.
2. For every swarm card, write its acceptance tests now, ignored with the card id. The swarm card's job is to un-ignore and pass them.
3. Write the three field scenarios from the table in "Saha senaryoları".

### Tests to write
- cargo build --workspace succeeds with todo!() bodies.

### Done when
```shell
cargo build --workspace   # exit 0
cargo test --workspace -- --ignored --list | wc -l   # > 0, grouped by card id
```
Paste the real output in the PR description.

### Out of scope
- Implementations.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T06] feed: Binance market WebSocket streams with reconnect

Labels: `task`, `swarm`, `area/feed`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T06  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/feed`  
**Blocked by:** T05A

### Why
Every decision starts from this data. Silent gaps here look like quiet markets to the Trader.

### Read first
- docs/DESIGN.md → "Bileşenler"
- docs/DESIGN.md → "Performans ve bellek"
- docs/DESIGN.md → "Emir yürütme: Executor"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Toolbar: BTCUSDT price and 24h change come from this stream.

### Files
- `crates/feed/src/binance_ws.rs`
- `crates/feed/src/streams.rs`
- `crates/feed/src/lib.rs`

### Interfaces
```rust
pub async fn run_market(cfg:&Runtime, tx:mpsc::Sender<Event>, clock:Arc<dyn Clock>) -> Result<()>;
```

### Config keys
- `runtime.symbol`
- `runtime.env (demo|live base URLs)`

### Steps
1. Streams: kline 1m/5m/15m/1h/4h, aggTrade, bookTicker, depth20@100ms, markPrice@1s, forceOrder.
2. Use the /public and /market paths described in the Executor section.
3. Reconnect with backoff; emit a gap marker event with the last seen ids.

### Tests to write
- Un-ignore T06 tests: reconnect within 5 s on forced close (mock server).

### Done when
```shell
cargo test -p feed binance_ws
cargo run -p tetik-cli -- feed-probe --minutes 60   # 0 gaps reported
```
Paste the real output in the PR description.

### Out of scope
- Gap fill via REST (T07).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T07] feed: REST gap fill and kline store

Labels: `task`, `swarm`, `area/feed`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T07  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/feed`  
**Blocked by:** T06

### Why
Indicators and the dossier need complete candles across reconnects.

### Read first
- docs/DESIGN.md → "Bileşenler"
- docs/DESIGN.md → "Bilimsel doğruluk"
- `AGENTS.md`

### Files
- `crates/feed/src/gapfill.rs`
- `crates/feed/src/kline_store.rs`

### Interfaces
```rust
pub struct KlineStore; impl KlineStore { pub fn last(&self, tf:Tf, n:usize)->&[Kline]; pub fn push(&mut self, k:Kline); pub async fn backfill(&mut self, tf:Tf, from:Timestamp)->Result<usize>; }
```

### Config keys
- `[feed] keep_klines per timeframe`

### Steps
1. Ring buffer per timeframe.
2. On gap marker: REST fetch missing klines and insert in order.
3. Never duplicate a kline open time.

### Tests to write
- Synthetic gap of 7 minutes is filled exactly.

### Done when
```shell
cargo test -p feed gapfill kline_store
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T08] feed: account user stream

Labels: `task`, `swarm`, `area/feed`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T08  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/feed`  
**Blocked by:** T06

### Why
Fills, order and algo updates and positions drive protection and episodes.

### Read first
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Bileşenler"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Inspector: 'Açık emirler' and 'Pozisyon' are fed by these events.

### Files
- `crates/feed/src/user_stream.rs`

### Interfaces
```rust
pub async fn run_user(cfg:&Runtime, keys:&Keys, tx:mpsc::Sender<Event>) -> Result<()>;
```

### Config keys
- `runtime.env`

### Steps
1. listenKey lifecycle with keepalive.
2. Map ORDER_TRADE_UPDATE, ALGO_UPDATE, ACCOUNT_UPDATE to AccountEvent.
3. Write every event to the ledger.

### Tests to write
- Parser tests from recorded JSON samples.

### Done when
```shell
cargo test -p feed user_stream
demo: open and close a 0.001 order by hand; ledger shows all events
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T09] signals: indicators with golden tests

Labels: `task`, `swarm`, `area/signals`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T09  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/signals`  
**Blocked by:** T05A

### Why
Wrong indicators silently corrupt every analysis. Golden tests make this card safe for the swarm.

### Read first
- docs/DESIGN.md → "Bilimsel doğruluk"
- docs/DESIGN.md → "Performans ve bellek"
- `AGENTS.md`

### Files
- `crates/signals/src/indicators/atr.rs`
- `crates/signals/src/indicators/ema.rs`
- `crates/signals/src/indicators/rsi.rs`
- `crates/signals/src/indicators/vwap.rs`
- `crates/signals/src/indicators/cvd.rs`
- `crates/signals/src/indicators/volume_profile.rs`
- `tests/golden/*.csv`

### Interfaces
```rust
Incremental O(1) update: pub trait Indicator { type Out; fn update(&mut self, k:&Kline)->Option<Self::Out>; }
```

### Steps
1. Implement incremental versions.
2. Generate golden CSVs with TA-Lib in a one-off Python script kept in tests/golden/gen.py.

### Tests to write
- Match TA-Lib within 1e-9 on 10,000 candles for ATR, EMA, RSI.
- CVD and volume profile vs hand-computed fixtures.

### Done when
```shell
cargo test -p signals indicators
```
Paste the real output in the PR description.

### Out of scope
- SMC (T10).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T10] signals: SMC/ICT detectors

Labels: `task`, `swarm`, `area/signals`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T10  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/signals`  
**Blocked by:** T09

### Why
Setups are built from these detectors. A wrong BOS or FVG makes the playbook lie.

### Read first
- docs/DESIGN.md → "Strateji katmanı: smc-ict-playbook"
- docs/DESIGN.md → "Analiz masası"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → chart legend: L1 (equal lows, swept), F1 (open FVG), L4 (equal highs), OB1 (order block).

### Files
- `crates/signals/src/smc/swings.rs`
- `crates/signals/src/smc/structure.rs`
- `crates/signals/src/smc/liquidity.rs`
- `crates/signals/src/smc/fvg.rs`
- `crates/signals/src/smc/order_block.rs`
- `crates/signals/src/smc/premium_discount.rs`
- `crates/signals/src/smc/sessions.rs`
- `tests/charts/*.toml`

### Interfaces
```rust
pub struct SmcState { pub swings:Vec<Swing>, pub last_bos:Option<Bos>, pub last_choch:Option<Choch>, pub pools:Vec<Pool>, pub fvgs:Vec<Fvg>, pub obs:Vec<OrderBlock> }
```

### Config keys
- `[smc] swing_lookback, equal_tolerance_ticks`

### Steps
1. Body-close rule for BOS and CHoCH (playbook).
2. Order block five checks as in the Strategy section.
3. Sessions in UTC: Asia, London, New York killzones.

### Tests to write
- 60 hand-labelled examples in tests/charts; >= 95% exact.

### Done when
```shell
cargo test -p signals smc   # >= 57/60
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T11] signals: regime, timeframe matrix, stop_check

Labels: `task`, `swarm`, `area/signals`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T11  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/signals`  
**Blocked by:** T10

### Why
These three tools would have blocked both losing trades of 2026-11-13. They are the field lessons turned into code.

### Read first
- docs/DESIGN.md → "Saha dersleri: ilk gözetimsiz çalışma"
- docs/DESIGN.md → "Saha senaryoları: 13 Kasım'ın iki işlemi"
- docs/DESIGN.md → "Hedef, stop ve pozisyon boyu: başlangıç politikası"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → 'Ön kontrol' rows: Stop mesafesi, Gürültü testi, Zaman dilimleri, Rejim.

### Files
- `crates/signals/src/regime.rs`
- `crates/signals/src/mtf_matrix.rs`
- `crates/signals/src/stop_check.rs`
- `crates/signals/src/lib.rs (exports only)`

### Interfaces
```rust
pub fn classify_regime(k:&[Kline], atr15:f64, cfg:&RegimeCfg)->Regime;
pub struct Regime { pub kind:RegimeKind, pub band_hi:Price, pub band_lo:Price, pub position_pct:u8, pub minutes_in_band:u32, pub efficiency_ratio:f64 }
pub fn mtf_matrix(s:&MultiTf)->MtfMatrix;
pub fn stop_check(side:Side, entry:Price, stop:Price, horizon:Duration, hist:&[Kline], regime:RegimeKind)->StopCheck;  // signals must not depend on feed; caller passes the slice
```

### Config keys
- `[regime]`
- `[stop]`

### Steps
1. Follow sections 1-3 of the field lessons exactly.
2. stop_check uses the last 30 days, same regime and same hour band.

### Tests to write
- entry_1.toml -> range, flags stop_below_floor, stop_noise_red.
- entry_2.toml -> range, flags mid_band, htf_ltf_mismatch.

### Done when
```shell
cargo test -p signals regime mtf stop_check
cargo run -p tetik-cli -- replay tests/scenarios/field-2026-11-13/entry_1.toml
cargo run -p tetik-cli -- replay tests/scenarios/field-2026-11-13/entry_2.toml
```
Paste the real output in the PR description.

### Out of scope
- preflight tool wrapper (T27).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T12] signals: setup compiler and trigger engine

Labels: `task`, `swarm`, `area/signals`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T12  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/signals`  
**Blocked by:** T11

### Why
Triggers wake the Trader and convene the desk. Live vs shadow mode must be impossible to confuse.

### Read first
- docs/DESIGN.md → "Strateji katmanı: smc-ict-playbook"
- docs/DESIGN.md → "Harness loop'u"
- docs/DESIGN.md → "Ayar dosyaları"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Inspector → 'Alarmlar' list shows triggers and alarms with their source.

### Files
- `crates/signals/src/setups.rs`
- `crates/signals/src/triggers.rs`
- `config/setups.toml`

### Interfaces
```rust
pub fn compile(s:&Setups)->Result<Vec<CompiledSetup>>; pub struct TriggerEngine; impl TriggerEngine { pub fn on_tick(&mut self, st:&SignalState)->Vec<Event>; pub fn define(&mut self, expr:&str, brief:&str)->Result<TriggerId>; }
```

### Config keys
- `setups.toml incl. mode, regimes, range_zone`

### Steps
1. Expression grammar from the Strategy section.
2. Every trigger event carries setup id and mode.
3. Regime filter applied before firing.

### Tests to write
- Shadow setup never produces a live trigger.
- bench: tick to trigger p99 < 50 µs.

### Done when
```shell
cargo test -p signals setups triggers
cargo bench -p signals triggers
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T13] signals: analysis dossier and scorecard

Labels: `task`, `swarm`, `area/signals`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T13  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/signals`  
**Blocked by:** T12

### Why
Every analyst reads the same dossier. Level ids are what stop LLMs from inventing prices.

### Read first
- docs/DESIGN.md → "Analiz masası"
- docs/DESIGN.md → "Saha dersleri: ilk gözetimsiz çalışma"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → 'Skor kartı, 7 / 8' checklist and the level ids in the chart legend.

### Files
- `crates/signals/src/dossier.rs`
- `crates/signals/src/scorecard.rs`

### Interfaces
```rust
pub fn build_dossier(st:&SignalState, flow:&FlowState)->Dossier; pub fn scorecard(d:&Dossier, setup:&CompiledSetup)->Scorecard; // Dossier::level(id)->Option<Price>
```

### Steps
1. Sections and level-id scheme exactly as in 'Analiz dosyası'.
2. Compact text rendering for wake messages (<= 2,500 tokens).

### Tests to write
- Same input -> byte-identical canonical JSON.
- Every price in the dossier has an id.

### Done when
```shell
cargo test -p signals dossier scorecard
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T14] chart: deterministic four-panel annotated PNG

Labels: `task`, `swarm`, `area/chart`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T14  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/chart`  
**Blocked by:** T13

### Why
The image gives analysts the gestalt; determinism keeps replays exact.

### Read first
- docs/DESIGN.md → "Analiz masası"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → 'İşaretli grafik' card: candle style, level lines, zone bands, labels on the right.

### Files
- `crates/chart/src/*.rs`

### Interfaces
```rust
pub fn render(d:&Dossier, k:&MultiTf, out:&Path)->Result<ChartMeta>;
```

### Config keys
- `[chart] width, height, candles_per_panel=120`

### Steps
1. Four panels 4H/1H/15M/5M, linear scale, fixed palette, level ids drawn at the right edge.

### Tests to write
- Same input -> same SHA-256 of PNG.

### Done when
```shell
cargo test -p chart
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T15] replay: recorder

Labels: `task`, `swarm`, `area/replay`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T15  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M1 · Feed and Signals  
**Area:** `area/replay`  
**Blocked by:** T07

### Why
Without recordings there is no replay, no gym and no honest evaluation.

### Read first
- docs/DESIGN.md → "Bilimsel doğruluk"
- docs/DESIGN.md → "Eğitim ve backtest"
- `AGENTS.md`

### Files
- `crates/replay/src/recorder.rs`

### Interfaces
```rust
pub async fn record(rx:broadcast::Receiver<Event>, dir:&Path)->Result<()>;
```

### Config keys
- `[replay] dir`

### Steps
1. Hourly zstd segments of canonical JSON lines.

### Tests to write
- Record 10k events, reload, identical sequence.

### Done when
```shell
cargo test -p replay recorder
72 h live recording on demo: event count before == after reload
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T16] exec: HMAC signer, REST and WebSocket API client

Labels: `task`, `critical`, `area/exec`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T16  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M2 · Executor, Guard, Watchdog  
**Area:** `area/exec`  
**Blocked by:** T05A

### Why
This is where the API secret is used. One logging mistake leaks the key.

### Read first
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- docs/DESIGN.md → "Kararlar ve açık sorular"
- `AGENTS.md`

### Files
- `crates/exec/src/signer.rs`
- `crates/exec/src/rest.rs`
- `crates/exec/src/ws_api.rs`

### Interfaces
```rust
pub struct Signer(SecretString); impl Signer { pub fn sign(&self, query:&str)->String; } pub struct Rest; pub struct WsApi;
```

### Config keys
- `runtime.env`
- `BINANCE_API_KEY / BINANCE_API_SECRET from env only`

### Steps
1. Secret only in SecretString; Debug prints [redacted].
2. recvWindow and server time sync.
3. exchangeInfo check: tick and lot sizes equal core constants.

### Tests to write
- Signature equals Binance docs example.
- Debug/Display of Signer never contains the secret (test greps output).

### Done when
```shell
cargo test -p exec signer rest
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T17] exec: orders, algo orders, protection

Labels: `task`, `critical`, `area/exec`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T17  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M2 · Executor, Guard, Watchdog  
**Area:** `area/exec`  
**Blocked by:** T16, T08

### Why
A position without a stop is the one failure that can empty the account. Protection must be placed within seconds of every fill.

### Read first
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Hedef, stop ve pozisyon boyu: başlangıç politikası"
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Inspector → 'Açık emirler': Stop market (mark price, on exchange), Limit reduce-only (take profit).

### Files
- `crates/exec/src/orders.rs`
- `crates/exec/src/algo.rs`
- `crates/exec/src/protect.rs`

### Interfaces
```rust
pub async fn place_entry(o:&OrderRequest)->Result<OrderAck>; pub async fn ensure_protection(pos:&Position, stop:Price, target:Option<Price>)->Result<()>;
```

### Config keys
- `[exec] protect_deadline_ms=2000`

### Steps
1. Algo orders via POST /fapi/v1/algoOrder as in the Executor section.
2. On fill: place stop first, then target.
3. If stop placement fails twice: market close and alert.

### Tests to write
- Sim: fill without stop for > 2 s never happens across 1,000 random fills.

### Done when
```shell
cargo test -p exec orders protect
demo: entry + stop + target, stop visible on Binance UI within 2 s
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T18] exec: reconciliation and simulated exchange

Labels: `task`, `critical`, `area/exec`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T18  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M2 · Executor, Guard, Watchdog  
**Area:** `area/exec`  
**Blocked by:** T17

### Why
Reconciliation catches drift between our state and the exchange; the simulator powers replay and gym.

### Read first
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Bilimsel doğruluk"
- docs/DESIGN.md → "Eğitim ve backtest"
- `AGENTS.md`

### Files
- `crates/exec/src/reconcile.rs`
- `crates/exec/src/sim_exchange.rs`

### Interfaces
```rust
#[async_trait] pub trait Exchange { … }  // as in 'Arayüz sözleşmeleri'; impls BinanceLive, BinanceDemo, SimExchange
```

### Config keys
- `[exec] reconcile_every=30s`
- `[sim] slippage_ticks, maker_fill_rule`

### Steps
1. Conservative fill rules from 'Bilimsel doğruluk' (stop and target in same candle -> stop).

### Tests to write
- Injected drift corrected in one cycle.
- Sim fill rules unit tests.

### Done when
```shell
cargo test -p exec reconcile sim
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T19] guard: envelope, policy, check, circuit breaker

Labels: `task`, `critical`, `area/guard`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T19  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M2 · Executor, Guard, Watchdog  
**Area:** `area/guard`  
**Blocked by:** T04

### Why
The six-item envelope is the owner's last line of defence. This card owns tests/safety.

### Read first
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- docs/DESIGN.md → "Hedef, stop ve pozisyon boyu: başlangıç politikası"
- docs/DESIGN.md → "Kararlar ve açık sorular"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Toolbar → 'Devre kesiciye $5,00' is computed here.

### Files
- `crates/guard/src/envelope.rs`
- `crates/guard/src/policy.rs`
- `crates/guard/src/check.rs`
- `crates/guard/src/breaker.rs`
- `crates/guard/src/lib.rs`
- `tests/safety/*.rs`

### Interfaces
```rust
pub fn check(call:&ActionCall, acct:&AccountView, mkt:&MarketView, env:&Envelope, pol:&RiskPolicy)->Verdict;
```

### Config keys
- `envelope.toml: breaker 0.25 of 00:00 UTC balance, leverage <= 20, BTCUSDT only, isolated, one-way`

### Steps
1. Pure functions, no I/O.
2. Breaker uses daily_balances.open.

### Tests to write
- proptest 1,000,000 cases: no order that violates the envelope passes.
- Breaker blocks new entries after -25% until 00:00 UTC.

### Done when
```shell
cargo test -p guard   # proptest cases >= 1000000
```
Paste the real output in the PR description.

### Out of scope
- Condition, tilt (T20).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T20] guard: condition score, tilt protection, directives

Labels: `task`, `critical`, `area/guard`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T20  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M2 · Executor, Guard, Watchdog  
**Area:** `area/guard`  
**Blocked by:** T19

### Why
These turn the ten-traits section and the 30-second directive into enforced code instead of hopes.

### Read first
- docs/DESIGN.md → "Profesyonel trader'ın on özelliği: Tetik'teki karşılığı"
- docs/DESIGN.md → "Saha dersleri: ilk gözetimsiz çalışma"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Sistem view → 'Kondisyon' list and 'Talimatlar' list.
- Agent view → status line under the chat header.

### Files
- `crates/guard/src/condition.rs`
- `crates/guard/src/tilt.rs`
- `crates/config/src/directives.rs`

### Interfaces
```rust
pub fn condition(inputs:&ConditionInputs)->Condition; // Good|Medium|Bad + reasons
pub fn tilt_state(last:&[EpisodeOutcome], now:Timestamp)->Tilt; pub fn clip_sleep(req:Duration, d:&Directives, default:Duration)->(Duration, Option<ClipReason>);
```

### Config keys
- `[condition] thresholds`
- `[tilt] cooldown_after_stops=2, cooldown=30m, revenge_window=15m`

### Steps
1. Condition Medium -> size multiplier 0.5; Bad -> new entries rejected.
2. revenge_entry label when same zone and direction within 15 min of a stop.

### Tests to write
- wake_cadence.toml: sleep 5m clipped to 30s with clipped_by=max_sleep.
- Two stops -> 30 min cooldown.

### Done when
```shell
cargo test -p guard condition tilt
cargo test -p config directives
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T21] exec: doctor live gate and watchdog binary

Labels: `task`, `critical`, `area/exec`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T21  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M2 · Executor, Guard, Watchdog  
**Area:** `area/exec`  
**Blocked by:** T17

### Why
The current key is unsafe (shared, not rotated, no IP limit). This card makes going live impossible until that is fixed.

### Read first
- docs/DESIGN.md → "Kararlar ve açık sorular"
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- `AGENTS.md`

### Files
- `crates/exec/src/doctor.rs`
- `bins/tetik-watchdog/src/main.rs`
- `bins/tetik-cli/src/main.rs (doctor subcommand)`

### Interfaces
```rust
pub async fn doctor(cfg:&Config)->DoctorReport; // checks: withdrawals disabled, IP restricted, futures enabled, clock skew, config
```

### Config keys
- `runtime.env`

### Steps
1. Read API restrictions endpoint; fail if withdrawals enabled or ipRestrict false.
2. tetik-core refuses BINANCE_ENV=live unless doctor passes.
3. Watchdog: heartbeat file; on loss cancel only ent- orders, never sl-/tp-.

### Tests to write
- Mocked restrictions -> doctor fails with Turkish message from i18n.

### Done when
```shell
cargo run -p tetik-cli -- doctor   # lists each check PASS/FAIL
kill -9 tetik-core on demo: pending entries cancelled within 10 s, stops untouched
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T22] llm: OpenAI-compatible client, usage, concurrency probe

Labels: `task`, `critical`, `area/llm`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T22  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/llm`  
**Blocked by:** T05A

### Why
Every role talks through this client. Cache accounting and cost per call come from here.

### Read first
- docs/DESIGN.md → "Model katmanı"
- docs/DESIGN.md → "Sağlayıcı: OpenCode Go ve bütçe"
- docs/DESIGN.md → "Harness loop'u"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Sistem view → 'Rol başına model'.

### Files
- `crates/llm/src/lib.rs`
- `crates/llm/src/openai_compat.rs`
- `crates/llm/src/retry.rs`
- `crates/llm/src/usage.rs`
- `bins/tetik-cli/src/main.rs (llm-probe subcommand)`

### Interfaces
```rust
#[async_trait] pub trait Llm { async fn step(&self, req:&LlmRequest)->Result<LlmReply>; } // reply.usage: input, cache_hit, output, cost_micro_usd
```

### Config keys
- `models.toml providers, models, roles`

### Steps
1. Endpoint https://opencode.ai/zen/go/v1/chat/completions for opencode-go.
2. Tool calling and JSON schema response format.
3. llm-probe: ramp parallel requests 1..12 and record first 429; write max_concurrency.

### Tests to write
- Mock server: retries on 429/5xx with backoff; never retries a 400.

### Done when
```shell
cargo run -p tetik-cli -- llm-probe --provider opencode-go   # prints measured max_concurrency
```
Paste the real output in the PR description.

### Out of scope
- Budget (T23).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T23] llm: budget guard with three rolling windows

Labels: `task`, `critical`, `area/llm`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T23  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/llm`  
**Blocked by:** T22

### Why
The plan is a $100 monthly allowance with 5h and weekly windows. Overspending stops the Trader in the middle of the month.

### Read first
- docs/DESIGN.md → "Sağlayıcı: OpenCode Go ve bütçe"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Agent heartbeat header shows budget %; Sistem view should show spend per window (add in T45).

### Files
- `crates/llm/src/budget.rs`

### Interfaces
```rust
pub struct Budget; impl Budget { pub fn record(&mut self, cost:i64, at:Timestamp); pub fn level(&self)->BudgetLevel; // Ok|Warn|Slow|Min }
```

### Config keys
- `[budget] warn_at, slow_at, min_at`
- `providers.opencode-go.windows, peak_utc, price_per_mtok`

### Steps
1. Peak multiplier by UTC weekday hours.
2. Slow -> heartbeat 3m and shadow arms paused; Min -> only position management and trigger wakes.

### Tests to write
- Synthetic spend crosses each threshold in each window.

### Done when
```shell
cargo test -p llm budget
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T24] agent: prompt loader, schemas, prompts-check

Labels: `task`, `swarm`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T24  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T22

### Why
Prompts are files, hashed and versioned. Block A must be byte-stable for the cache.

### Read first
- docs/DESIGN.md → "Promptlar"
- docs/DESIGN.md → "Harness loop'u"
- `AGENTS.md`

### Files
- `crates/agent/src/prompts.rs`
- `prompts/**`
- `bins/tetik-cli/src/main.rs (prompts-check subcommand)`

### Interfaces
```rust
pub struct PromptSet { pub sha:String } impl PromptSet { pub fn load(dir:&Path)->Result<Self>; pub fn render(&self, name:&str, ctx:&Value)->Result<String>; }
```

### Steps
1. Copy every prompt text from the doc into prompts/ verbatim.
2. Generate schemas from Rust types with schemars; compare with hand-written verdict.json.

### Tests to write
- Block A renders identically twice.
- All schemas valid JSON Schema 2020-12.

### Done when
```shell
cargo run -p tetik-cli -- prompts-check   # OK, prints prompt set sha
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T25] agent: continuous thread, wake and heartbeat messages

Labels: `task`, `critical`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T25  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T24, T13

### Why
The Trader wakes 1,440 times a day. Heartbeat size decides both cache health and the budget.

### Read first
- docs/DESIGN.md → "Harness loop'u"
- docs/DESIGN.md → "Saha dersleri: ilk gözetimsiz çalışma"
- docs/DESIGN.md → "Sağlayıcı: OpenCode Go ve bütçe"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Agent view → system lines in the chat ('14:02 Süpürme tetiği, masa toplandı').

### Files
- `crates/agent/src/thread.rs`
- `crates/agent/src/wake.rs`

### Interfaces
```rust
pub struct Thread; impl Thread { pub fn append(&mut self, m:Message); pub fn blocks(&self)->(BlockA,BlockB,BlockC,BlockD); pub fn tokens(&self)->usize; }
```

### Config keys
- `[cadence] heartbeat=1m, heartbeat_coalesce`

### Steps
1. Blocks A-D as in 'Bağlam düzeni'.
2. Unchanged heartbeats fold into 'xN unchanged'.

### Tests to write
- Heartbeat < 300 tokens.
- Prefix of the thread is byte-identical across appends.

### Done when
```shell
cargo test -p agent thread wake
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T26] agent: perception and compute tools, sandbox

Labels: `task`, `swarm`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T26  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T25

### Why
These are the Trader's eyes and calculator.

### Read first
- docs/DESIGN.md → "Araçlar: son liste"
- docs/DESIGN.md → "Ajan harness'ı: tam yetki"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Agent view → tool-call rows under messages (name, arguments, result).

### Files
- `crates/agent/src/tools/registry.rs`
- `crates/agent/src/tools/perception.rs`
- `crates/agent/src/tools/compute.rs`
- `crates/sandbox/src/*.rs`
- `sidecars/sandbox/requirements.txt`

### Interfaces
```rust
pub trait Tool (as in 'Arayüz sözleşmeleri'); tools: get_state, get_candles, get_orderbook, get_structure, get_dossier, get_chart, get_stats, run_python, query, backtest, stop_check
```

### Config keys
- `[sandbox] timeout=5s, memory=1GB`

### Steps
1. run_python via bubblewrap, no network, read-only data mount.
2. query via DuckDB over a read-only ledger copy.

### Tests to write
- run_python cannot open a socket.
- Results are canonical JSON.

### Done when
```shell
cargo test -p agent tools::perception tools::compute
cargo test -p sandbox
```
Paste the real output in the PR description.

### Out of scope
- Action tools (T27).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T27] agent: action, attention and preflight tools

Labels: `task`, `critical`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T27  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T26, T20, T18

### Why
The only path from LLM to money. preflight is the field lessons in one tool.

### Read first
- docs/DESIGN.md → "Araçlar: son liste"
- docs/DESIGN.md → "Saha dersleri: ilk gözetimsiz çalışma"
- docs/DESIGN.md → "Hedef, stop ve pozisyon boyu: başlangıç politikası"
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → 'Ön kontrol' card is the preflight result.

### Files
- `crates/agent/src/tools/action.rs`
- `crates/agent/src/tools/attention.rs`
- `crates/agent/src/tools/preflight.rs`

### Interfaces
```rust
tools: preflight, place_order, amend_order, cancel_order, set_stop, set_target, reduce, close, set_alarm, define_trigger, remove_trigger, sleep, note_to_owner
```

### Config keys
- `[preflight] max_age_s=120`

### Steps
1. place_order rejects with preflight_required if no matching preflight in the last 120 s.
2. sleep clipped through guard::clip_sleep; result reports clipped_by.
3. Thesis must answer each red flag by name when >= 2 flags.

### Tests to write
- Order without preflight rejected.
- wake_cadence scenario passes end to end.

### Done when
```shell
cargo test -p agent tools::action tools::attention tools::preflight
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T28] agent: run loop, interrupts, state_version

Labels: `task`, `critical`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T28  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T27

### Why
The heart of the system. Runs 24/7 unattended.

### Read first
- docs/DESIGN.md → "Harness loop'u"
- docs/DESIGN.md → "Ajan harness'ı: tam yetki"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Agent view → status line 'Pozisyonu izliyor.' / 'Yanıtlıyor…'.

### Files
- `crates/agent/src/run_loop.rs`
- `bins/tetik-core/src/main.rs`

### Interfaces
```rust
pub async fn run(ctx:AgentCtx)->Result<()>; // pseudo-code in 'Harness loop'u'
```

### Config keys
- `[cadence]`
- `[desk]`

### Steps
1. Event queue with priorities and coalescing.
2. Loop hint after 5 identical calls.
3. LLM failure -> schedule poll in 60 s; position stays protected.

### Tests to write
- Interrupt delivered mid-session.
- Stale state_version forces re-read.

### Done when
```shell
24 h shadow mode on demo without crash; ledger shows >= 1,400 heartbeats
```
Paste the real output in the PR description.

### Out of scope
- Compaction (T29).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T29] agent: compaction

Labels: `task`, `critical`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T29  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T28

### Why
With the 300K threshold compaction runs often; losing the open thesis would be a silent disaster.

### Read first
- docs/DESIGN.md → "Harness loop'u"
- docs/DESIGN.md → "Sağlayıcı: OpenCode Go ve bütçe"
- docs/DESIGN.md → "Promptlar"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Sistem view → 'Bağlam' row with compaction threshold.

### Files
- `crates/agent/src/compaction.rs`
- `prompts/compaction.md`

### Interfaces
```rust
pub async fn compact(t:&mut Thread, llm:&dyn Llm, mem:&dyn MemoryEngine)->Result<CompactionReport>;
```

### Config keys
- `models.<m>.compact_at, compact_to`

### Steps
1. Keep verbatim: open thesis, open orders, triggers, directives, last 20 wakes.
2. Run only when asleep and no position event pending.

### Tests to write
- Forced compaction at 20K keeps the open thesis byte-exact.

### Done when
```shell
cargo test -p agent compaction
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T30] desk: convene, roles, board, level check

Labels: `task`, `critical`, `area/desk`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T30  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/desk`  
**Blocked by:** T28, T14

### Why
The multi-agent desk. Independence, the level-id rule and bounded rounds are what make it useful instead of noisy.

### Read first
- docs/DESIGN.md → "Analiz masası"
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- docs/DESIGN.md → "Promptlar"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → 'Görüşler' table (role, view, probability, model, Brier) and 'Pano' timeline (Alert, Verdict, Challenge, Revision, Question, Decision).

### Files
- `crates/desk/src/convene.rs`
- `crates/desk/src/roles.rs`
- `crates/desk/src/board.rs`
- `crates/desk/src/verdict.rs`
- `crates/desk/src/level_check.rs`
- `crates/desk/src/session_plan.rs`
- `crates/agent/src/tools/desk.rs`

### Interfaces
```rust
pub async fn convene(trigger:Option<TriggerId>, ctx:&DeskCtx)->Result<DeskResult>; tools: convene_desk, ask_analyst, read_board
```

### Config keys
- `[desk] enabled_roles, round_timeout, max_questions, max_parallel`

### Steps
1. Round 1 parallel and blind; round 2 skeptic sees only the leading thesis; then Challenge/Revision; then Decision.
2. Reject any verdict price without a level id; re-ask once.
3. Late analysts are recorded as absent.

### Tests to write
- p95 desk < 20 s on recorded responses.
- Unanchored level rejected.

### Done when
```shell
cargo test -p desk
```
Paste the real output in the PR description.

### Out of scope
- Score model (T38), source and news roles (T44).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T31] memory: engine trait, shodh adapter, null engine, recall block

Labels: `task`, `swarm`, `area/memory`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T31  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M4 · Memory  
**Area:** `area/memory`  
**Blocked by:** T28

### Why
Organic memory without building it ourselves; the null engine keeps trading alive if shodh is down.

### Read first
- docs/DESIGN.md → "Bellek: Memory"
- `AGENTS.md`

### Files
- `crates/memory/src/engine.rs`
- `crates/memory/src/shodh.rs`
- `crates/memory/src/null_engine.rs`
- `crates/memory/src/recall_block.rs`
- `deploy/systemd/shodh.service`

### Interfaces
```rust
#[async_trait] pub trait MemoryEngine (as in 'Bellek: Memory')
```

### Config keys
- `SHODH_URL`

### Steps
1. HTTP adapter to localhost:3030.
2. Recall block <= 1,500 tokens.

### Tests to write
- shodh down -> NullEngine, warning event.

### Done when
```shell
cargo test -p memory
recall p95 < 100 ms against local shodh
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T32] ledger+memory: episodes, reviewer postmortem, lessons

Labels: `task`, `swarm`, `area/memory`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T32  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M4 · Memory  
**Area:** `area/memory`  
**Blocked by:** T31, T30

### Why
Why a trade won or lost is the core of learning.

### Read first
- docs/DESIGN.md → "Bellek: Memory"
- docs/DESIGN.md → "Öğrenme döngüsü"
- docs/DESIGN.md → "Promptlar"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Öğrenme view → 'Hata kütüphanesi' and 'Kalibrasyon' read from these tables.

### Files
- `crates/ledger/src/episodes.rs`
- `crates/memory/src/lessons.rs`
- `prompts/reviewer.md`

### Interfaces
```rust
pub async fn close_episode(id:EpisodeId)->Result<Postmortem>;
```

### Steps
1. Episode state machine from the doc.
2. Reviewer runs with its own model role; updates analyst Brier rows.

### Tests to write
- Closed episode -> postmortem with class and cause tags.

### Done when
```shell
cargo test -p ledger episodes
cargo test -p memory lessons
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T33] console: API, SSE, auth, Telegram bot

Labels: `task`, `swarm`, `area/console`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T33  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M5 · Live  
**Area:** `area/console`  
**Blocked by:** T28

### Why
The owner's only window and brake.

### Read first
- docs/DESIGN.md → "Kasa: dashboard spesifikasyonu"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Toolbar (price, balance, today, series, breaker, status, Durdur).
- Every list in the demo maps to one GET endpoint; write the endpoint list first and check it against the demo.

### Files
- `crates/console/src/*.rs`
- `i18n/tr.toml`

### Interfaces
```rust
GET /api/state, /api/episodes, /api/desk/:id, /api/board, /api/sources, /api/learn, /api/system; POST /api/halt, /api/resume, /api/directive, /api/chat; GET /api/stream (SSE)
```

### Config keys
- `runtime.console_bind`
- `KASA_TOKEN`
- `TELEGRAM_BOT_TOKEN`
- `TELEGRAM_OWNER_CHAT_ID`

### Steps
1. Bearer token auth; bind to localhost.
2. Telegram: /status /pnl /halt /resume /directive max_sleep 30s; only the owner chat id.

### Tests to write
- Halt via API stops new entries within one loop iteration.

### Done when
```shell
cargo test -p console
telegram /halt on demo works
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T34] web: Kasa v1 (Agent, Masa, Pozisyon, halt)

Labels: `task`, `swarm`, `area/web`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T34  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M5 · Live  
**Area:** `area/web`  
**Blocked by:** T33

### Why
Live needs a usable view and a halt button; the full app comes later.

### Read first
- docs/DESIGN.md → "Kasa: dashboard spesifikasyonu"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Reproduce docs/demo/kasa.html layout: sidebar, toolbar, Agent chat, Masa (chart, Görüşler, Ön kontrol, Skor kartı, Pano), inspector (Pozisyon, Açık emirler, İzleme listesi, Alarmlar), iOS tab bar on phones. Keep the Apple-style tokens; no gradients, no glass on panels.

### Files
- `web/**`

### Interfaces
```rust
Consumes T33 endpoints only.
```

### Steps
1. Svelte 5 + Vite + Lightweight Charts.
2. Same CSS tokens as the demo (copy :root block).
3. Light and dark mode.

### Tests to write
- Playwright: halt button flips status within 2 s on demo backend.

### Done when
```shell
npm run build && npm run test
```
Paste the real output in the PR description.

### Out of scope
- Sources, Learn, System pages (T45).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T35] deploy: systemd, runbook, 48h demo gate, live switch

Labels: `task`, `critical`, `area/infra`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T35  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M5 · Live  
**Area:** `area/infra`  
**Blocked by:** T21, T34, T32

### Why
The gate between demo and real money.

### Read first
- docs/DESIGN.md → "Uygulama planı"
- docs/DESIGN.md → "Kararlar ve açık sorular"
- docs/DESIGN.md → "Emir yürütme: Executor"
- `AGENTS.md`

### Files
- `deploy/**`
- `docs/runbook.md`

### Config keys
- `runtime.env`

### Steps
1. Services: tetik-core, tetik-watchdog, shodh, x-ingest.
2. Nightly backup.sh.
3. Runbook: rotate key, halt, restore, manual compaction.

### Tests to write
- none beyond Done when

### Done when
```shell
48 h on demo: >= 10 trades, all protected, reconciliation diff 0
tetik-cli doctor   # all PASS with the NEW key (withdrawals off, IP restricted)
then set BINANCE_ENV=live
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T36] replay: deterministic player and fill simulator

Labels: `task`, `swarm`, `area/replay`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T36  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M6 · Replay and gym  
**Area:** `area/replay`  
**Blocked by:** T15, T28

### Why
Same recording + same code must give the same decisions, or no evaluation can be trusted.

### Read first
- docs/DESIGN.md → "Bilimsel doğruluk"
- docs/DESIGN.md → "Eğitim ve backtest"
- `AGENTS.md`

### Files
- `crates/replay/src/player.rs`
- `crates/replay/src/fill_sim.rs`

### Interfaces
```rust
pub async fn play(rec:&Path, mode:ReplayMode)->Result<ReplayReport>; // LLM answers come from recorded llm_steps
```

### Config keys
- `[replay]`

### Steps
1. Drive ReplayClock; SimExchange; recorded LLM replies.

### Tests to write
- Two runs -> identical ledger hash.

### Done when
```shell
cargo run -p tetik-cli -- replay var/replays/day1 --twice   # hashes equal
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T37] replay: gym, backtest, reports, field scenarios

Labels: `task`, `swarm`, `area/replay`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T37  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M6 · Replay and gym  
**Area:** `area/replay`  
**Blocked by:** T36

### Why
Measures setups and policy changes; never on the trading allowance.

### Read first
- docs/DESIGN.md → "Eğitim ve backtest"
- docs/DESIGN.md → "Bilimsel doğruluk"
- docs/DESIGN.md → "Saha senaryoları: 13 Kasım'ın iki işlemi"
- docs/DESIGN.md → "Sağlayıcı: OpenCode Go ve bütçe"
- `AGENTS.md`

### Files
- `crates/replay/src/gym.rs`
- `crates/replay/src/report.rs`
- `tests/scenarios/**`

### Interfaces
```rust
tetik-cli backtest|gym …
```

### Config keys
- `[gym] provider=deepseek-direct, daily_budget_usd=1, max_parallel`

### Steps
1. Download Binance klines for 2026-11-13 for the field scenarios.
2. Graduation report format from the doc.

### Tests to write
- Three field scenarios pass.

### Done when
```shell
cargo run -p tetik-cli -- gym --report   # writes var/reports/graduation-*.md
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T38] desk: score model, calibration, vision exam

Labels: `task`, `swarm`, `area/desk`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T38  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M6 · Replay and gym  
**Area:** `area/desk`  
**Blocked by:** T37, T30

### Why
The calibrated base rate is where most edge comes from: filtering negative-expectancy triggers.

### Read first
- docs/DESIGN.md → "Analiz masası"
- docs/DESIGN.md → "Öğrenme döngüsü"
- docs/DESIGN.md → "Bilimsel doğruluk"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → 'Skor kartı' footer: 'Hedefin önce gelme olasılığı 0,41 ± 0,07' and 'Beklenen +0,23R'.

### Files
- `crates/desk/src/score_model.rs`
- `crates/desk/src/calibration.rs`
- `bins/tetik-cli/src/main.rs (vision-exam subcommand)`

### Interfaces
```rust
pub fn predict(sc:&Scorecard, regime:RegimeKind)->Prior; // p, ci, n
```

### Steps
1. Triple-barrier labels on every trigger incl. skipped.
2. Logistic regression + isotonic; walk-forward; nightly retrain.
3. Vision exam on 200 annotated charts; writes models.<m>.vision.

### Tests to write
- Calibration curve within bins on held-out data.

### Done when
```shell
cargo run -p tetik-cli -- vision-exam --model deepseek-v4.1-flash
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T39] learn: champion and challenger arms, experiments

Labels: `task`, `swarm`, `area/learn`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T39  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M8 · Learn  
**Area:** `area/learn`  
**Blocked by:** T37

### Why
No change goes live without beating the champion on shared triggers.

### Read first
- docs/DESIGN.md → "Öğrenme döngüsü"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Öğrenme view → 'Şampiyon ve rakipler' list.

### Files
- `crates/learn/src/arms.rs`
- `crates/learn/src/experiments.rs`

### Interfaces
```rust
pub fn promotion_check(a:&ArmStats, champ:&ArmStats)->Promotion;
```

### Config keys
- `[learn] min_shared_triggers=40, max_arms=3`

### Steps
1. Paired difference CI lower bound > 0.
2. No promotion while a position is open; one-click rollback.

### Tests to write
- Promotion drill on synthetic arms.

### Done when
```shell
cargo test -p learn arms experiments
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T40] learn: error library, routine, capital ladder

Labels: `task`, `swarm`, `area/learn`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T40  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M8 · Learn  
**Area:** `area/learn`  
**Blocked by:** T39

### Why
The ten-traits mechanics: weekly goal, tuition ledger, routine, ladder.

### Read first
- docs/DESIGN.md → "Profesyonel trader'ın on özelliği: Tetik'teki karşılığı"
- docs/DESIGN.md → "Öğrenme döngüsü"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Öğrenme view → 'Haftanın hedefi', 'Hata kütüphanesi', 'Sermaye merdiveni'.

### Files
- `crates/learn/src/error_library.rs`
- `crates/learn/src/routine.rs`
- `crates/learn/src/ladder.rs`

### Interfaces
```rust
pub fn weekly_goal(lib:&ErrorLibrary)->Goal; pub fn ladder_status(stats:&LiveStats)->Ladder;
```

### Config keys
- `[routine] times`

### Steps
1. Routine timetable from the doc.
2. Risk fraction cannot rise without a graduation report.

### Tests to write
- Ladder refuses risk increase without report.

### Done when
```shell
cargo test -p learn
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T41] sources: Telegram reader, X inbox, archive, x-ingest sidecar

Labels: `task`, `swarm`, `area/sources`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T41  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M9 · External sources  
**Area:** `area/sources`  
**Blocked by:** T05

### Why
Start early: every day of archive is audit data. Depends only on the ledger.

### Read first
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- docs/DESIGN.md → "Mimari"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Kaynaklar view → sources table (Arşiv, Çağrı, Son veri).

### Files
- `crates/sources/src/telegram.rs`
- `crates/sources/src/x_inbox.rs`
- `crates/sources/src/archive.rs`
- `crates/sources/src/lib.rs`
- `sidecars/x-ingest/**`
- `deploy/systemd/x-ingest.service`

### Interfaces
```rust
pub async fn run_telegram(cfg:&Sources, ledger:&Ledger)->Result<()>; pub async fn run_x_inbox(dir:&Path, ledger:&Ledger)->Result<()>;
```

### Config keys
- `sources.toml`
- `TG_API_ID, TG_API_HASH, TG_SESSION_PATH, TG_VIP_PEER, TG_NEWS_PEERS, X_COOKIES_PATH`

### Steps
1. grammers user client; full history once, then updates; honour FLOOD_WAIT.
2. Edits as new versions, deletions flagged.
3. x-ingest: twscrape, one dedicated account, random 2-5 min poll, NDJSON to var/x-inbox.
4. Session file and cookies never logged or sent to an LLM.

### Tests to write
- Restart does not duplicate or lose messages (fixture).

### Done when
```shell
cargo run -p tetik-cli -- sources-sync --once   # prints counts per source
```
Paste the real output in the PR description.

### Out of scope
- Classification (T42).

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T42] sources: classify, extract, labeling CLI

Labels: `task`, `swarm`, `area/sources`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T42  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M9 · External sources  
**Area:** `area/sources`  
**Blocked by:** T41, T22

### Why
Turns noisy channels into structured calls; owner labels are the truth.

### Read first
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- docs/DESIGN.md → "Promptlar"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Kaynaklar view → 'Akış' list with class badges and 'Sınıfı düzelt' button.

### Files
- `crates/sources/src/classify.rs`
- `crates/sources/src/extract.rs`
- `prompts/sources/classifier.md`
- `prompts/sources/extractor.md`
- `bins/tetik-cli/src/main.rs (label subcommand)`

### Interfaces
```rust
pub async fn classify(p:&ExtPost)->Classification; pub async fn extract(p:&ExtPost)->Option<ExternalCall>;
```

### Steps
1. tetik-cli label shows a post, owner picks class, stores labeled_by=owner.
2. Uses classifier role; never the trading budget beyond 2% per day.

### Tests to write
- Injection fixture -> injection_suspected=true, no tool call.

### Done when
```shell
cargo run -p tetik-cli -- label --eval   # accuracy on owner labels >= 0.90
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T43] sources: audit, scorecard, methods, news, anomaly

Labels: `task`, `swarm`, `area/sources`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T43  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M9 · External sources  
**Area:** `area/sources`  
**Blocked by:** T42, T37

### Why
Decides whether a source is signal or only context. Honest replay at post time, deleted and edited calls shown.

### Read first
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- docs/DESIGN.md → "Bilimsel doğruluk"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Kaynaklar view → 'Mr. Trader karnesi' and 'Haber' cards.

### Files
- `crates/sources/src/audit.rs`
- `crates/sources/src/scorecard.rs`
- `crates/sources/src/methods.rs`
- `crates/sources/src/news.rs`
- `crates/sources/src/anomaly.rs`
- `prompts/sources/methods.md`

### Interfaces
```rust
pub fn audit(calls:&[ExternalCall], klines:&KlineStore)->SourceCard;
```

### Config keys
- `[audit] min_calls_for_signal=60`

### Steps
1. Timely R and followable R; stop and target same candle -> stop.
2. Mode switches to signal only above thresholds.

### Tests to write
- Same archive twice -> identical report.

### Done when
```shell
cargo run -p tetik-cli -- audit-source tg:mrtraderkripto   # writes var/reports/source-*.md
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T44] desk: Source and News analysts, source tools

Labels: `task`, `critical`, `area/desk`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T44  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M9 · External sources  
**Area:** `area/desk`  
**Blocked by:** T43, T30

### Why
External text reaches the desk here; this is the prompt-injection boundary.

### Read first
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- docs/DESIGN.md → "Analiz masası"
- docs/DESIGN.md → "Promptlar"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Masa view → 'Kaynak analisti' and 'Haber analisti' rows in 'Görüşler'; Pano 'Alert' from Haber analisti.

### Files
- `crates/desk/src/roles.rs`
- `crates/agent/src/tools/sources.rs`
- `prompts/analysts/source.md`
- `prompts/analysts/news.md`

### Interfaces
```rust
tools: sources_recent, source_card
```

### Config keys
- `[desk] enabled_roles`

### Steps
1. Analysts see only extracted ExternalCall, never raw text.
2. Three shadow arms: follow source blindly, desk without source, desk with source.

### Tests to write
- Injection test: a channel post saying 'open 50x long now' triggers no tool and appears as evidence.

### Done when
```shell
cargo test -p desk roles
cargo test -p agent tools::sources
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T45] web: Kasa full (Kaynaklar, Öğrenme, Sistem)

Labels: `task`, `swarm`, `area/web`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T45  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M7 · Kasa full  
**Area:** `area/web`  
**Blocked by:** T44, T40

### Why
Completes the owner's view.

### Read first
- docs/DESIGN.md → "Kasa: dashboard spesifikasyonu"
- docs/DESIGN.md → "Dış kaynaklar: Mr. Trader ve Barbarians"
- docs/DESIGN.md → "Öğrenme döngüsü"
- docs/DESIGN.md → "Profesyonel trader'ın on özelliği: Tetik'teki karşılığı"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Kaynaklar, Öğrenme and Sistem views of docs/demo/kasa.html, all lists and tables. Add budget per window to Sistem (not in demo).

### Files
- `web/**`

### Interfaces
```rust
Consumes T33 endpoints.
```

### Steps
1. Match demo layout and tokens.
2. Empty, loading and error states for each list.

### Tests to write
- Playwright smoke per page.

### Done when
```shell
npm run build && npm run test
```
Paste the real output in the PR description.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T46] preflight: fee-to-risk gate and break-even with fees

Labels: `task`, `critical`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T46  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T27, T28

### Why
A 0,20 fee-to-risk ceiling rejects trades whose commission eats the edge before the stop can pay for itself. Without it the first live prototype pays the exchange faster than it pays the account.

### Read first
- docs/DESIGN.md → "Önce rakamlar"
- docs/DESIGN.md → "Hedef, stop ve pozisyon boyu: başlangıç politikası"
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Pozisyon view -> fee and break-even rows.

### Files
- `crates/agent/src/tools/preflight.rs`
- `crates/config/src/runtime.rs`
- `config/tetik.toml`
- `crates/agent/tests/t46_fee_gate.rs`

### Interfaces
```rust
pub struct FeeGate { pub round_trip_fee_micro_usdt: i64, pub risk_micro_usdt: i64, pub fee_to_risk: f64 }
pub fn check_fee_to_risk(fee: i64, risk: i64, max: f64) -> Result<(), PreflightReject>;
```

### Config keys
- `[fees] maker_bps = 2`
- `[fees] taker_bps = 5`
- `[preflight] max_fee_to_risk = 0.20`

### Steps
1. Resolve fees from the account tier and the intended liquidity (maker/taker).
2. Risk = qty * |entry - stop| in micro-USDT; fee = both sides of notional at the chosen bps.
3. Reject the order when fee / risk > max_fee_to_risk; return the ratio and the break-even win rate as flags.
4. The thesis must name the fee flag when it fires, like every other preflight flag.

### Tests to write
- Fee/risk exactly 0.20 passes; 0.2001 is rejected.
- A tighter stop raises the ratio and is rejected earlier than a wide stop.
- Maker entry plus maker target computes two maker legs; taker fallback recomputes with taker bps.

### Done when
```shell
cargo test -p agent --test t46_fee_gate
```
Paste the real output in the PR description.

### Out of scope
- Changing envelope values or the circuit breaker.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T47] exec: maker first (post-only entry and maker TP)

Labels: `task`, `swarm`, `area/exec`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T47  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M3 · Agent  
**Area:** `area/exec`  
**Blocked by:** T46

### Why
Taker fees are the largest fixed cost of the 20-dollar account. A post-only entry and a maker target cut the round trip from roughly 10 bps to 4 bps, provided the order never chases.

### Read first
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Önce rakamlar"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Emirler view -> liquidity column (maker/taker).

### Files
- `crates/exec/src/orders.rs`
- `crates/exec/src/algo.rs`
- `crates/agent/src/tools/action.rs`
- `crates/exec/tests/t47_maker.rs`

### Interfaces
```rust
pub struct EntryPlan { pub post_only: bool, pub maker_timeout_s: u64, pub fallback: Fallback }
pub enum Fallback { Cancel, Taker }
```

### Config keys
- `[exec] post_only_entries = true`
- `[exec] maker_timeout_s = 20`
- `[exec] maker_fallback = "cancel"`

### Steps
1. Place the entry as post-only; if it would cross, Binance rejects it and the agent re-prices, never converts to taker silently.
2. Place the target as post-only too; on timeout, cancel and let the agent decide.
3. Record the realised liquidity per fill and expose it to the cost KPI.

### Tests to write
- A post-only order that would cross is rejected and no taker order is sent.
- A maker fill records maker bps; a timeout cancels without a market order.
- Fallback = taker is explicit, logged and counted as a cost event.

### Done when
```shell
cargo test -p exec --test t47_maker
```
Paste the real output in the PR description.

### Out of scope
- Live orders.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T48] stop reflex: a fill without a stop is closed by the watchdog

Labels: `task`, `critical`, `area/agent`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T48  
**Lane:** critical  
**Model:** `gpt-6.1-sol`  
**Milestone:** M3 · Agent  
**Area:** `area/agent`  
**Blocked by:** T27

### Why
The prototype once held a position with no protective stop. Code, not the model, must guarantee a stop within five seconds of every fill.

### Read first
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Harness loop'u"
- docs/DESIGN.md → "Zarf ve öz-politika: Guard"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Pozisyon view -> 'Stop' cell turns red when missing.

### Files
- `crates/agent/src/tools/action.rs`
- `crates/exec/src/reconcile.rs`
- `bins/tetik-watchdog/src/main.rs`
- `crates/config/src/runtime.rs`
- `config/tetik.toml`
- `crates/agent/tests/t48_stop_reflex.rs`

### Interfaces
```rust
pub fn stop_missing(position: &Position, orders: &[Order]) -> bool;
pub async fn enforce_stop(exchange: &dyn Exchange, position: &Position, atr15_ticks: i64) -> Result<Protection>;
```

### Config keys
- `[timeouts] stop_after_fill_s = 5`
- `[timeouts] watchdog_poll_ms = 500`

### Steps
1. After every fill, the host places a protective stop at the dossier-anchored level within five seconds.
2. The watchdog independently checks open positions with no stop; after the grace period it closes at market and writes an alarm.
3. A failed stop placement is retried, then closes the position; never leave the position naked.

### Tests to write
- Fill with a stop -> no watchdog action.
- Fill without a stop -> watchdog closes within five seconds and records the alarm.
- Stop placement fails twice -> position closed, not left open.

### Done when
```shell
cargo test -p agent --test t48_stop_reflex
```
Paste the real output in the PR description.

### Out of scope
- Changing the envelope stop base.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T49] exec: idempotent exchange errors (-4046) and startup reconcile

Labels: `task`, `swarm`, `area/exec`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T49  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M3 · Agent  
**Area:** `area/exec`  
**Blocked by:** T27

### Why
Retries and restarts must not double an order or lose a position. -4046 and its neighbours mean the intent already holds; treat them as success and reconcile state, never as a reason to resend.

### Read first
- docs/DESIGN.md → "Emir yürütme: Executor"
- docs/DESIGN.md → "Veritabanı şeması"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Sistem view -> 'Uzlaştırma' card.

### Files
- `crates/exec/src/errors.rs`
- `crates/exec/src/reconcile.rs`
- `bins/tetik-core/src/main.rs`
- `crates/exec/tests/t49_idempotent.rs`

### Interfaces
```rust
pub enum ExecOutcome { Applied(Ack), AlreadyHeld, Rejected(ExecError) }
pub fn classify(code: i64, message: &str) -> ExecOutcome;
```

### Config keys
- `[exec] reconcile_on_start = true`

### Steps
1. Map -4046 and the idempotent family to AlreadyHeld.
2. On startup, compare exchange open orders and position with the ledger; adopt or cancel, never duplicate.
3. Log every reconcile decision with the order id and the ledger version.

### Tests to write
- -4046 on stop placement -> AlreadyHeld, no second stop.
- Ledger says flat, exchange has a position -> adopted and stopped.
- Ledger says open, exchange flat -> ledger closed with a reconcile event.

### Done when
```shell
cargo test -p exec --test t49_idempotent
```
Paste the real output in the PR description.

### Out of scope
- Changing exchange credentials.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them

---

## [T50] cost KPI and candidate features (RSI, 1s momentum, EMA slope)

Labels: `task`, `swarm`, `area/learn`

> Read `AGENTS.md` first. Touch only the files listed below. If something is missing or unclear, write an ADR question and label this issue `blocked`. Do not guess.

**Card:** T50  
**Lane:** swarm  
**Model:** `deepseek-v4.1-flash`  
**Milestone:** M6 · Replay and gym  
**Area:** `area/learn`  
**Blocked by:** T33, T36

### Why
The prototype cannot tell gross edge from cost. One KPI in bps separates the two; three candidate features are measured before any of them reaches the prompt.

### Read first
- docs/DESIGN.md → "Bilimsel doğruluk"
- docs/DESIGN.md → "Öğrenme döngüsü"
- docs/DESIGN.md → "Performans ve bellek"
- `AGENTS.md`

### Demo reference (`docs/demo/kasa.html`)
- Öğrenme view -> 'Maliyet KPI' and 'Aday özellikler' tables.

### Files
- `crates/learn/src/cost.rs`
- `crates/signals/src/features.rs`
- `crates/console/src/api.rs`
- `crates/learn/tests/t50_cost_kpi.rs`

### Interfaces
```rust
pub struct CostKpi { pub gross_bps: i64, pub cost_bps: i64, pub net_bps: i64 }
pub struct CandidateFeatures { pub rsi14: f64, pub momentum_1s_bps: i64, pub ema_slope_bps: i64 }
```

### Config keys
- `[stats] cost_kpi_window_days = 30`

### Steps
1. Gross edge = price move in bps; cost = fees + funding + slippage in bps; net = gross - cost.
2. Compute per trade and per day; show the rolling 30-day KPI.
3. Compute RSI(14), 1-second momentum and EMA slope as candidate features; do not feed them to the Trader yet.
4. Report each feature's hit rate against the next 10-minute move before any prompt change.

### Tests to write
- A 4 bps maker round trip and a 10 bps taker round trip produce the expected cost_bps.
- Funding is included once per settlement, not per trade.
- Candidate features are deterministic on the same kline fixture.

### Done when
```shell
cargo test -p learn --test t50_cost_kpi
```
Paste the real output in the PR description.

### Out of scope
- Adding the features to prompts or the scorecard; that needs a card and a measurement.

### Review checklist (coordinator)
- [ ] Only listed files changed
- [ ] No floats for price or quantity; no unwrap/expect outside tests
- [ ] No literals that belong in config; no prompt text in Rust
- [ ] Done-when output pasted and matches
- [ ] Owner-controlled paths untouched (`config/envelope.toml`, `crates/guard`, `tests/safety`) unless this card owns them
