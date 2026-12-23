-- Experiment 004 episode dataset (default path: var/lab/episodes.sqlite).
--
-- Research data only. This file is not a ledger and grants no trading
-- permission. Prices are e8 integers as in the V02 candles table, and R values
-- are integer parts per million (1R = 1000000), so no money value is a float.
--
-- Signals and conditions hold only what was known at decision_ms. Outcomes live
-- in their own table so that sample sizes can be counted before any result is
-- computed. Holdout outcomes are refused until a row exists in holdout_opens.

PRAGMA foreign_keys = ON;

CREATE TABLE runs (
    run_id         INTEGER PRIMARY KEY,
    stage          TEXT NOT NULL CHECK (stage IN ('plan', 'settle')),
    plan_sha256    TEXT NOT NULL CHECK (length(plan_sha256) = 64),
    dataset_sha256 TEXT NOT NULL CHECK (length(dataset_sha256) = 64),
    git_commit     TEXT NOT NULL CHECK (length(git_commit) = 40),
    params_json    TEXT NOT NULL,
    created_ms     INTEGER NOT NULL           -- metadata, excluded from digests
) STRICT;

-- Point-in-time universe: a symbol is tradable only inside its own interval.
CREATE TABLE universe (
    symbol          TEXT    NOT NULL,
    from_ms         INTEGER NOT NULL,
    to_ms           INTEGER NOT NULL CHECK (to_ms > from_ms),
    rank            INTEGER NOT NULL CHECK (rank BETWEEN 1 AND 20),
    quote_volume_e8 INTEGER NOT NULL,         -- median daily, trailing 180 days
    PRIMARY KEY (symbol, from_ms)
) STRICT, WITHOUT ROWID;

-- The pre-registered family. Exactly these rows form M for Benjamini-Hochberg.
CREATE TABLE candidates (
    candidate_id TEXT PRIMARY KEY,
    setup_id     TEXT    NOT NULL CHECK (setup_id IN ('sweep_reversal', 'target_first_fvg')),
    timeframe    TEXT    NOT NULL CHECK (timeframe IN ('1h', '4h')),
    condition_id TEXT    NOT NULL,
    direction    INTEGER NOT NULL CHECK (direction IN (1, -1)),  -- +1 take, -1 skip
    UNIQUE (setup_id, timeframe, condition_id, direction)
) STRICT;

CREATE TABLE signals (
    signal_id     INTEGER PRIMARY KEY,
    run_id        INTEGER NOT NULL REFERENCES runs (run_id),
    symbol        TEXT    NOT NULL,
    setup_id      TEXT    NOT NULL CHECK (setup_id IN ('sweep_reversal', 'target_first_fvg')),
    timeframe     TEXT    NOT NULL CHECK (timeframe IN ('1h', '4h')),
    side          TEXT    NOT NULL CHECK (side IN ('long', 'short')),
    decision_ms   INTEGER NOT NULL,           -- close time of the signal bar
    expires_ms    INTEGER NOT NULL CHECK (expires_ms > decision_ms),
    cluster_key   TEXT    NOT NULL,           -- 1h: 2024-03-09, 4h: 2024-W10 (UTC)
    split         TEXT    NOT NULL CHECK (split IN ('discovery', 'embargo', 'holdout')),
    entry_e8      INTEGER NOT NULL CHECK (entry_e8 > 0),
    stop_e8       INTEGER NOT NULL CHECK (stop_e8 > 0),
    target_e8     INTEGER NOT NULL CHECK (target_e8 > 0),
    atr_e8        INTEGER NOT NULL CHECK (atr_e8 > 0),
    status        TEXT    NOT NULL CHECK (status IN ('armed', 'rejected')),
    reject_reason TEXT,
    evidence_json TEXT    NOT NULL,           -- swing, pool, sweep and FVG bar times
    UNIQUE (symbol, setup_id, timeframe, side, decision_ms),
    CHECK ((status = 'rejected') = (reject_reason IS NOT NULL)),
    CHECK ((side = 'long'  AND stop_e8 < entry_e8 AND target_e8 > entry_e8)
        OR (side = 'short' AND stop_e8 > entry_e8 AND target_e8 < entry_e8))
) STRICT;

CREATE INDEX signals_by_group ON signals (setup_id, timeframe, split, decision_ms, symbol);

-- value NULL means an input was missing. It is never read as "not in condition".
CREATE TABLE conditions (
    signal_id    INTEGER NOT NULL REFERENCES signals (signal_id),
    condition_id TEXT    NOT NULL,
    value        INTEGER CHECK (value IN (0, 1)),
    input_ms     INTEGER,                     -- newest datum used
    PRIMARY KEY (signal_id, condition_id),
    CHECK (value IS NULL OR input_ms IS NOT NULL)
) STRICT, WITHOUT ROWID;

CREATE TABLE outcomes (
    signal_id     INTEGER PRIMARY KEY REFERENCES signals (signal_id),
    run_id        INTEGER NOT NULL REFERENCES runs (run_id),
    fill          TEXT    NOT NULL CHECK (fill IN ('filled', 'expired', 'overlap', 'no_data')),
    opened_ms     INTEGER,
    closed_ms     INTEGER,
    exit_e8       INTEGER,
    exit_reason   TEXT CHECK (exit_reason IN ('target', 'stop', 'time')),
    gross_r_ppm   INTEGER,
    fee_r_ppm     INTEGER CHECK (fee_r_ppm >= 0),
    slip_r_ppm    INTEGER CHECK (slip_r_ppm >= 0),
    funding_r_ppm INTEGER,                    -- positive when paid
    net_r_ppm     INTEGER GENERATED ALWAYS AS
                  (gross_r_ppm - fee_r_ppm - slip_r_ppm - funding_r_ppm) STORED,
    mae_r_ppm     INTEGER,
    mfe_r_ppm     INTEGER,
    CHECK (
        (fill = 'filled' AND closed_ms >= opened_ms AND exit_e8 > 0
         AND exit_reason IS NOT NULL AND net_r_ppm IS NOT NULL
         AND mae_r_ppm IS NOT NULL AND mfe_r_ppm IS NOT NULL)
        OR
        (fill <> 'filled' AND opened_ms IS NULL AND closed_ms IS NULL
         AND exit_e8 IS NULL AND exit_reason IS NULL AND gross_r_ppm IS NULL
         AND fee_r_ppm IS NULL AND slip_r_ppm IS NULL AND funding_r_ppm IS NULL)
    ),
    CHECK (fill <> 'filled' OR (opened_ms IS NOT NULL AND closed_ms IS NOT NULL
                                AND exit_e8 IS NOT NULL))
) STRICT;

-- One row at most: the holdout is opened once.
CREATE TABLE holdout_opens (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    opened_ms      INTEGER NOT NULL,
    survivors_json TEXT    NOT NULL,          -- candidate ids frozen before opening
    approved_by    TEXT    NOT NULL
) STRICT;

CREATE TRIGGER conditions_no_lookahead BEFORE INSERT ON conditions
WHEN NEW.input_ms > (SELECT decision_ms FROM signals WHERE signal_id = NEW.signal_id)
BEGIN SELECT RAISE(ABORT, 'condition uses data after decision_ms'); END;

CREATE TRIGGER outcomes_need_armed_signal BEFORE INSERT ON outcomes
WHEN (SELECT status FROM signals WHERE signal_id = NEW.signal_id) <> 'armed'
BEGIN SELECT RAISE(ABORT, 'rejected signal cannot have an outcome'); END;

CREATE TRIGGER outcomes_open_after_decision BEFORE INSERT ON outcomes
WHEN NEW.opened_ms < (SELECT decision_ms FROM signals WHERE signal_id = NEW.signal_id)
BEGIN SELECT RAISE(ABORT, 'fill precedes decision_ms'); END;

CREATE TRIGGER outcomes_holdout_sealed BEFORE INSERT ON outcomes
WHEN (SELECT split FROM signals WHERE signal_id = NEW.signal_id) = 'holdout'
     AND NOT EXISTS (SELECT 1 FROM holdout_opens)
BEGIN SELECT RAISE(ABORT, 'holdout is sealed'); END;

-- Recorded evidence is append-only.
CREATE TRIGGER signals_immutable    BEFORE UPDATE ON signals
BEGIN SELECT RAISE(ABORT, 'signals are append-only'); END;
CREATE TRIGGER conditions_immutable BEFORE UPDATE ON conditions
BEGIN SELECT RAISE(ABORT, 'conditions are append-only'); END;
CREATE TRIGGER outcomes_immutable   BEFORE UPDATE ON outcomes
BEGIN SELECT RAISE(ABORT, 'outcomes are append-only'); END;

-- Fields required by 001c, at a fixed notional risk of 100 USDT per trade
-- (1R = 100000000 micro-USD, so 1 ppm of R = 100 micro-USD).
CREATE VIEW episodes AS
SELECT s.signal_id             AS id,
       s.setup_id, s.timeframe, s.symbol, s.side, s.split, s.cluster_key,
       s.decision_ms, o.opened_ms, o.closed_ms,
       o.net_r_ppm * 100       AS pnl_micro_usd,
       o.net_r_ppm / 1000000.0 AS r_multiple
FROM signals s JOIN outcomes o USING (signal_id)
WHERE o.fill = 'filled';

-- R3 evidence items: one mean per cluster and condition side. This, not the
-- single trade, is the unit counted toward the 50 / 200 minimums.
CREATE VIEW evidence_items AS
SELECT s.setup_id, s.timeframe, c.condition_id, s.split, s.cluster_key,
       c.value              AS in_condition,
       COUNT(*)             AS episodes,
       MIN(s.decision_ms)   AS first_decision_ms,
       AVG(o.net_r_ppm) / 1000000.0 AS net_r
FROM signals s
JOIN outcomes o   USING (signal_id)
JOIN conditions c USING (signal_id)
WHERE o.fill = 'filled' AND c.value IS NOT NULL
GROUP BY s.setup_id, s.timeframe, c.condition_id, s.split, s.cluster_key, c.value;

-- Outcome-blind upper bound on evidence items, available before any settle run.
CREATE VIEW planned_items AS
SELECT s.setup_id, s.timeframe, c.condition_id, s.split, c.value AS in_condition,
       COUNT(*)                      AS signals,
       COUNT(DISTINCT s.cluster_key) AS max_items
FROM signals s JOIN conditions c USING (signal_id)
WHERE s.status = 'armed' AND c.value IS NOT NULL
GROUP BY s.setup_id, s.timeframe, c.condition_id, s.split, c.value;
