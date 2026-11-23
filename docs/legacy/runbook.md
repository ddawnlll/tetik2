# Tetik runbook

Operational procedures for a host that runs Tetik. Everything here is written so
that it can be executed without reading the source.

## Layout on the host

| Path | What it holds |
| --- | --- |
| `/opt/tetik` | the git checkout, `bin/tetik-core`, `bin/tetik-watchdog`, `bin/tetik-archive`, `bin/tetik-dataset` |
| `/opt/tetik/config` | the running configuration (envelope, models, tetik.toml) |
| `/opt/tetik/var` | ledger, heartbeat, replays, reports |
| `/etc/tetik/tetik.env` | secrets, mode 0600, owned by `tetik` |
| `/var/backups/tetik` | nightly ledger and config backups |

Install the units:

```sh
sudo install -m 0644 deploy/systemd/tetik-core.service     /etc/systemd/system/
sudo install -m 0644 deploy/systemd/tetik-watchdog.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/tetik-backup.service   /etc/systemd/system/
sudo install -m 0644 deploy/systemd/tetik-backup.timer     /etc/systemd/system/
sudo install -m 0644 deploy/systemd/tetik-shadow.service   /etc/systemd/system/
sudo install -m 0644 deploy/systemd/tetik-archive.service  /etc/systemd/system/
sudo install -m 0600 -o tetik -g tetik deploy/tetik.env.example /etc/tetik/tetik.env
sudo install -m 0755 deploy/backup.sh /opt/tetik/deploy/backup.sh
sudo systemctl daemon-reload
sudo systemctl enable --now tetik-core tetik-watchdog tetik-archive tetik-backup.timer
```

The watchdog starts after the core so a boot does not look like a dead core. It
keeps running when the core is stopped: that is the point.

## Start, stop, check

```sh
systemctl status tetik-core tetik-watchdog
journalctl -u tetik-core -f
journalctl -u tetik-watchdog -n 50
```

`tetik-watchdog` writes `var/watchdog-alarms.jsonl`; every line is one action it
took on its own. If that file grows while the core is healthy, the core is too
slow to protect its fills and the incident is a core problem, not a watchdog one.

## Halt (the owner's brake)

The brake has three layers today, in order of speed:

1. `tetik-core` reads a `Halt` command and marks the guard halted before another
   model call; it also cancels every resting regular order and keeps the
   protective algos. From that moment the guard refuses every new entry with the
   clause `halted`.
2. The ledger records the halt. A restart re-latches the guard from
   `LedgerReader::owner_halt()`, so killing the process does not undo the brake.
3. The watchdog is independent of both and keeps the naked-position guarantee.

To halt without the console: `systemctl stop tetik-core`. That is safe because
the watchdog keeps enforcing stops, but it is not the same as a guard halt: the
next start resumes trading unless a halt was recorded. Prefer the console button
or the Telegram command, which write the ledger event.

A `Resume` takes effect at the next start. There is no in-process unhalt.

## Demo gate

The 48-hour demo gate is one command. It starts the process itself, samples
health every 30 seconds, stops it the way systemd does, and writes the evidence
the owner signs. It writes only under `var/gate/`; it never edits `config/` or
the ledger.

```sh
sudo -u tetik /opt/tetik/deploy/gate.sh --hours 48
just gate --hours 48                  # from a development checkout
```

Before starting, the script checks that the configuration loads, the ledger
opens, `var/` is writable, free disk is above the reserve, `tetik-cli doctor` is
green (real runs only), and `var/heartbeat` is older than the grace period. It
exits non-zero with one line naming the check that failed and starts nothing.

While the run is alive it appends one JSON line per sample to
`var/gate/<run>/health.jsonl`: process alive, heartbeat age, last ledger event
age, RSS, `guard_halted`, halt and resume counts, ledger events. The run goes
red immediately, naming the sample that caught it, on any of:

- the process dies before the deadline (more than `--restarts` times, default 0),
- the heartbeat is older than `--stale-seconds` (default 90),
- the ledger receives no event for 10 minutes,
- an entry reaches the exchange after a halt.

For a real `--hours` run, the gate sends `SIGTERM` at the deadline, waits up to
30 seconds, runs `PRAGMA quick_check`, and writes
`var/gate/<run>/report.md`.

For `--shadow` with the real `tetik-shadow` binary, the runtime owns its
`--minutes` deadline. The gate keeps sampling after its own deadline and waits
up to 120 additional seconds for the runtime to exit naturally. A live sample
at or after the requested deadline proves that the child survived long enough.
If polling first observes the child dead after the deadline, that observation
alone is ambiguous: the real binary may resolve it only with a successful
summary whose `interrupted:false` and `minutes` exactly match the request.
The fallback acceptance harness has no such summary proof and fails closed
when the polling boundary is ambiguous. An early exit, nonzero exit,
interrupted summary, missing/malformed summary, or duration mismatch is a
failure. If the runtime does not exit within the grace period, the gate stops
it and reports FAIL. The runner type is named in the report.

```sh
tail -1 var/gate/*/report.md           # gate: PASS or gate: FAIL <reason>
```

The shadow drill needs no exchange keys and keeps its ledger inside the run
directory, so it cannot touch the production ledger:

```sh
deploy/gate.sh --shadow --minutes 2
deploy/gate.sh --shadow --minutes 2 --fail-fast-on-stale-heartbeat
```

The second command is the dead-heartbeat drill: with no fresh shadow
`state.json` snapshot, the report must end `gate: FAIL` within one sample and
name the staleness it saw.

A metric the script cannot read is recorded as `unreadable` and fails the
verdict; it never reports an unmeasured zero. Today the trading process does not
persist its in-memory run report, so a real `--hours` gate records `unreadable`
for wakes, tool calls, denials, entries after halt and max wake latency, and
therefore fails until the core exposes those numbers. The shadow gate reads them
from the `shadow-acceptance` summary and is the drill that proves the sampling.
## Shadow deployment (no exchange keys)

The shadow unit runs the shadow runtime as a service: the production public
demo feed, the real model, and no exchange key, so it never sends an order. Use
it for the demo gate and for watching the console; never as a substitute for
`tetik-core`.

```sh
sudo install -m 0644 deploy/systemd/tetik-shadow.service /etc/systemd/system/
sudo install -m 0600 -o tetik -g tetik /dev/null /etc/tetik/tetik-shadow.env
sudoedit /etc/tetik/tetik-shadow.env   # model key and KASA_TOKEN only
sudo systemctl daemon-reload
sudo systemctl start tetik-shadow
journalctl -u tetik-shadow -f
```

The unit reads `/etc/tetik/tetik-shadow.env` (mode 0600, owner `tetik`), never
`/etc/tetik/tetik.env`. It needs the real model key plus `KASA_TOKEN` for the
console. It must not receive
`BINANCE_API_KEY` or `BINANCE_API_SECRET`; without exchange credentials the
binary cannot place an order even if the loop asks for one. State lives under
`/opt/tetik/var/shadow`, and the console binds only to
`127.0.0.1:8081` (`TETIK_SHADOW_CONSOLE_BIND`), so reach it through an SSH
tunnel like the main console. `Restart=always` keeps the shadow process
attached across a crash; it is a stand-alone unit and does not conflict with
the core, so run it on a host that is not trading live, or stop the core first
when both would share the same `var/` subdirectories.

## Market archive (V01)

`tetik-archive` records public USD-M market data, never account data and never
an order. Every five-minute cell it stores the eligible USDT-margined perpetual
universe ranked by 24h quote volume (`max_symbols`), mark price and funding,
open interest, and the taker buy/sell ratio. The unit runs from `/opt/tetik`,
so the database is `var/archive/market.sqlite` and the thresholds come from
`config/archive.toml`, next to every other configuration file. No API key and no
`EnvironmentFile` is involved: every endpoint is public, so the unit cannot sign
an order even by accident.

```sh
sudo install -m 0644 deploy/systemd/tetik-archive.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now tetik-archive
journalctl -u tetik-archive -f
```

Read the completeness report over the last 24 hours. It opens the database
read-only and prints present, missing and never-attempted cells per dataset,
with the recorded reason for every missing cell; it never estimates a gap.

```sh
cd /opt/tetik && sudo -u tetik bin/tetik-archive report --hours 24
```

The archiver is a single writer: leaving it running is the normal case, and a
reader never blocks it. If you need to move or inspect the file, stop the unit
first so the WAL is checkpointed.
Collection stops with exit code 2 when the disk budget (`max_disk_mib`) is
spent, and with exit code 3 when the exchange has banned the host's IP. Nothing
is deleted automatically in either case: a human decides what leaves the disk or
when the ban has lifted.

## Historical dataset and event labels (V02/V03)

`tetik-dataset` fills the research database from the public Binance USD-M
monthly archive at `data.binance.vision`. It never touches the exchange account,
holds no key, and writes one SQLite file, `var/dataset/market.sqlite`
(`config/dataset.toml`). Every archive is checksum-verified before parsing, a
month is written in one transaction, and a rerun skips months already recorded,
so a backfill can be stopped and resumed. A symbol-month that fails is recorded
with its reason and does not stop the run.

A full refresh is five commands, in this order:

```sh
just dataset sync --dry-run            # list the planned symbol-months
just dataset sync --no-funding         # 24 months of 5m klines
just dataset sync                      # the same months plus funding
just dataset report --from 2024-11 --to 2026-10
just dataset aggregate                 # candles -> UTC days
just dataset label                     # days -> labels
just dataset baserate                  # the denominator, not a strategy
```

- The default window is the 24 months ending with the previous UTC month; the
  current month is not written until it closes.
- `--limit N` bounds one run and defers the rest; the next run continues with
  the same plan. `--symbols A,B` restricts the run, `--interval` changes the
  kline interval.
- The run stops with exit code 2 when the database plus the kept raw archives
  pass `max_disk_mib` (20 GiB), and exit code 1 when any symbol-month failed.
  Nothing is deleted automatically in either case.
- `report` prints the point-in-time universe per month: expected symbols,
  present symbols, the missing names and the failed symbol-months. `aggregate`
  builds `days` (open/high/low/close, quote volume, candle count and a
  `complete` flag) and `label` builds `labels` (return and high excursion
  against the previous close, plus the `up20`/`up40` flags from `[label]` in
  `config/dataset.toml`). Both are idempotent and rebuild in place.
- `baserate` prints how often a +20% / +40% day happens at all, per month. Every
  V2 signal is measured against it after costs; it is not a strategy result and
  a high hit count proves nothing until the comparison is run.

A 24-month, roughly 300-symbol 5m backfill is about 7,000 archives and takes
hours. Run it detached and poll the log; it writes only under `var/dataset/`:

```sh
setsid nohup just dataset sync --no-funding >var/dataset/backfill.log 2>&1 &
tail -f var/dataset/backfill.log
```

Funding is a second pass over the same months and is much smaller. Re-running
the same command after an interruption is safe and skips what is already
recorded.

## Rotate the exchange key

```sh
sudo systemctl stop tetik-core
sudoedit /etc/tetik/tetik.env        # replace BINANCE_API_KEY / BINANCE_API_SECRET
sudo /opt/tetik/bin/tetik-cli doctor # must print PASS for API restrictions
sudo systemctl start tetik-core
```

`doctor` reads the API restrictions and refuses the live gate when it cannot. Do
not start live until it passes. See "live switch" below.

## Restore a backup

```sh
sudo systemctl stop tetik-core
sudo cp /var/backups/tetik/ledger-<stamp>.sqlite /opt/tetik/var/ledger.sqlite
sudo tar -xzf /var/backups/tetik/config-<stamp>.tar.gz -C /opt/tetik
sudo chown tetik:tetik /opt/tetik/var/ledger.sqlite
sudo systemctl start tetik-core
```

The ledger is the source of truth for episodes, guard snapshots and the cost KPI.
Restoring it rewinds the agent's memory to that snapshot; the exchange position is
reconciled at startup by `exec::reconcile`, not by the backup.

## Manual compaction

Compaction happens inside the agent when the context crosses the configured
threshold. To force it, ask the trading thread through the console chat; there is
no offline command, because compaction needs the live thread.

## Live switch

`config/tetik.toml` sets `runtime.env = "demo"`. Live requires all of:

1. `BINANCE_ENV=live` in `/etc/tetik/tetik.env` and the config env switched to
   `live`; the code refuses a mismatch.
2. `tetik-cli doctor` green, including the API restrictions and the leverage
   bracket comparison. If `maintenance_margin_rate` is unset, doctor says so and
   the crash stop keeps using the initial-margin distance (see ADR 0007).
3. 48 hours of demo operation with no halt, no watchdog alarm and no naked
   position, recorded in `var/ledger.sqlite`.
4. The owner's explicit decision. Nothing in the repository enables live by itself.

## Incident checklist

1. Position without a stop? The watchdog places the crash stop or closes. Check
   `var/watchdog-alarms.jsonl`.
2. Entries refused with `breaker_state_unavailable` or `rollover_tick_missing`?
   The 00:00 UTC rollover tick has not run; the loop must be alive.
3. Entries refused with `stale_price`? The feed is behind
   `max_price_age_ms`; check the kline stream before blaming the guard.
4. Entries refused with `dossier_incomplete`? The signal state is not ready yet;
   the order path is failing closed on purpose.
5. `policy_daily_loss_unavailable`? The income stream cannot be read; entries stay
   closed until it recovers.
