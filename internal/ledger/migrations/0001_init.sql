CREATE TABLE events      (id INTEGER PRIMARY KEY, ts_ms INTEGER NOT NULL, kind TEXT NOT NULL,
                          payload BLOB NOT NULL);
CREATE TABLE sessions    (id INTEGER PRIMARY KEY, started_ms INTEGER, ended_ms INTEGER,
                          reason TEXT, state_version INTEGER, condition TEXT);
CREATE TABLE llm_steps   (id INTEGER PRIMARY KEY, session_id INTEGER, role TEXT, model TEXT,
                          provider TEXT, prompt_sha TEXT, input_tokens INTEGER,
                          cache_hit_tokens INTEGER, output_tokens INTEGER,
                          cost_micro_usd INTEGER, latency_ms INTEGER, request_blob BLOB,
                          response_blob BLOB);
CREATE TABLE orders      (client_id TEXT PRIMARY KEY, exchange_id TEXT, kind TEXT, side TEXT,
                          price_ticks INTEGER, qty_lots INTEGER, status TEXT, episode_id INTEGER,
                          created_ms INTEGER, updated_ms INTEGER);
CREATE TABLE fills       (id INTEGER PRIMARY KEY, client_id TEXT, price_ticks INTEGER,
                          qty_lots INTEGER, fee_micro_usd INTEGER, maker INTEGER, ts_ms INTEGER);
CREATE TABLE episodes    (id INTEGER PRIMARY KEY, setup_id TEXT, mode TEXT, side TEXT,
                          snapshot_id INTEGER, thesis_json TEXT, preflight_json TEXT,
                          opened_ms INTEGER, closed_ms INTEGER, pnl_micro_usd INTEGER,
                          r_multiple REAL, mae_ticks INTEGER, mfe_ticks INTEGER,
                          postmortem_json TEXT, policy_version INTEGER, playbook_version INTEGER,
                          prompt_set_sha TEXT, arm TEXT DEFAULT 'champion');
CREATE TABLE daily_balances (day TEXT PRIMARY KEY, open_micro_usd INTEGER, close_micro_usd INTEGER);
CREATE TABLE directives  (id INTEGER PRIMARY KEY, kind TEXT, value TEXT, set_by TEXT,
                          set_ms INTEGER, expires_ms INTEGER, active INTEGER);
CREATE TABLE budget      (ts_ms INTEGER, provider TEXT, model TEXT, cost_micro_usd INTEGER);
