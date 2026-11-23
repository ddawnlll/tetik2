CREATE TABLE desks       (id INTEGER PRIMARY KEY, trigger_id TEXT, dossier_id INTEGER,
                          chart_path TEXT, started_ms INTEGER, ended_ms INTEGER, decision TEXT);
CREATE TABLE board       (id INTEGER PRIMARY KEY, desk_id INTEGER, ts_ms INTEGER, author TEXT,
                          type TEXT CHECK (type IN ('Alert','Verdict','Challenge','Revision',
                          'Question','Answer','Decision')), round INTEGER, body_json TEXT);
CREATE TABLE verdicts    (id INTEGER PRIMARY KEY, desk_id INTEGER, role TEXT, model TEXT,
                          direction TEXT, p_win REAL, round INTEGER, outcome_hit INTEGER);
