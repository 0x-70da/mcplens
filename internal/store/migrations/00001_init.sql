-- +goose Up
CREATE TABLE servers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    command TEXT NOT NULL DEFAULT '',
    first_seen TEXT NOT NULL,
    last_seen TEXT NOT NULL
);

CREATE TABLE sessions (
    id TEXT PRIMARY KEY,
    server_id INTEGER NOT NULL REFERENCES servers (id),
    command TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    ended_at TEXT
);

CREATE TABLE events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL REFERENCES sessions (id),
    time TEXT NOT NULL,
    direction TEXT NOT NULL,
    kind TEXT NOT NULL,
    method TEXT NOT NULL DEFAULT '',
    rpc_id TEXT,
    latency_ms REAL,
    size_bytes INTEGER NOT NULL,
    payload TEXT NOT NULL,
    error TEXT
);

CREATE INDEX idx_events_session ON events (session_id, id);
CREATE INDEX idx_events_time ON events (time);
CREATE INDEX idx_events_method ON events (method);
CREATE INDEX idx_sessions_server ON sessions (server_id, started_at);

-- +goose Down
DROP TABLE events;
DROP TABLE sessions;
DROP TABLE servers;
