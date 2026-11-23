CREATE TABLE ext_posts   (source TEXT, msg_id TEXT, version INTEGER, posted_ms INTEGER,
                          received_ms INTEGER, text TEXT, media_paths TEXT, reply_to TEXT,
                          deleted INTEGER DEFAULT 0, PRIMARY KEY (source, msg_id, version));
CREATE TABLE ext_class   (source TEXT, msg_id TEXT, class TEXT, confidence REAL,
                          injection_suspected INTEGER, labeled_by TEXT);   -- model | owner
CREATE TABLE ext_calls   (id INTEGER PRIMARY KEY, source TEXT, msg_id TEXT, symbol TEXT,
                          side TEXT, entry_lo_ticks INTEGER, entry_hi_ticks INTEGER,
                          stop_ticks INTEGER, targets_json TEXT, extraction_conf REAL,
                          audit_timely_r REAL, audit_followable_r REAL, audit_status TEXT);
CREATE TABLE source_cards (source TEXT PRIMARY KEY, mode TEXT, calls INTEGER,
                          timely_r_mean REAL, followable_r_mean REAL, followable_r_lcb REAL,
                          halflife_s INTEGER, deleted_or_edited INTEGER, updated_ms INTEGER);
