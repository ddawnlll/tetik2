-- Persist one UTC snapshot and breaker latch per day in integer micro-USDT.
CREATE TABLE guard_state (
    day_utc INTEGER PRIMARY KEY,
    opening_balance_micro_usdt INTEGER NOT NULL CHECK (opening_balance_micro_usdt > 0),
    source TEXT NOT NULL CHECK (source IN ('recorded', 'reconstructed', 'bootstrap', 'owner_set')),
    recorded_at_ms INTEGER NOT NULL,
    tripped INTEGER NOT NULL DEFAULT 0 CHECK (tripped IN (0, 1)),
    tripped_at_ms INTEGER,
    reason_code TEXT,
    CHECK ((tripped = 0 AND tripped_at_ms IS NULL AND reason_code IS NULL)
        OR (tripped = 1 AND tripped_at_ms IS NOT NULL AND reason_code IS NOT NULL))
);
