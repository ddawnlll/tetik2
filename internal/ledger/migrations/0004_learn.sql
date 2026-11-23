CREATE TABLE arms        (id TEXT PRIMARY KEY, description TEXT, config_json TEXT,
                          started_ms INTEGER, status TEXT);
CREATE TABLE experiments (id INTEGER PRIMARY KEY, hypothesis TEXT, metric TEXT,
                          expected TEXT, start_episode INTEGER, horizon INTEGER, result TEXT);
CREATE TABLE lessons     (id INTEGER PRIMARY KEY, text TEXT, scope TEXT, status TEXT,
                          support INTEGER, contradict INTEGER);
