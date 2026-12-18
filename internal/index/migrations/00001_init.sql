-- +goose Up
CREATE TABLE hosts (
    host_id    TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);

CREATE TABLE sessions (
    id             INTEGER PRIMARY KEY,
    uid            TEXT NOT NULL UNIQUE,
    harness        TEXT NOT NULL,
    host_id        TEXT NOT NULL,
    host_name      TEXT NOT NULL DEFAULT '',
    profile        TEXT NOT NULL DEFAULT '',
    native_id      TEXT NOT NULL,
    platform       TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL DEFAULT '',
    cwd            TEXT NOT NULL DEFAULT '',
    git_repo       TEXT NOT NULL DEFAULT '',
    model          TEXT NOT NULL DEFAULT '',
    started_at     INTEGER NOT NULL,
    ended_at       INTEGER,
    parent_uid     TEXT,
    parent_kind    TEXT,
    meta           TEXT NOT NULL DEFAULT '{}',
    source_deleted INTEGER NOT NULL DEFAULT 0,
    msg_count      INTEGER NOT NULL DEFAULT 0,
    last_at        INTEGER NOT NULL,
    meta_hash      TEXT NOT NULL DEFAULT '',
    content_hash   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_last ON sessions(last_at DESC);
CREATE INDEX sessions_native ON sessions(native_id);
CREATE INDEX sessions_parent ON sessions(parent_uid);

CREATE TABLE messages (
    id           INTEGER PRIMARY KEY,
    session_uid  TEXT NOT NULL REFERENCES sessions(uid) ON DELETE CASCADE,
    uid          TEXT NOT NULL,
    ord          INTEGER NOT NULL,
    role         TEXT NOT NULL,
    text         TEXT NOT NULL DEFAULT '',
    reasoning    TEXT NOT NULL DEFAULT '',
    tool_calls   TEXT NOT NULL DEFAULT '',
    tool_call_id TEXT NOT NULL DEFAULT '',
    tool_name    TEXT NOT NULL DEFAULT '',
    tool_names   TEXT NOT NULL DEFAULT '',
    tool_io      TEXT NOT NULL DEFAULT '',
    time         INTEGER NOT NULL,
    model        TEXT NOT NULL DEFAULT '',
    hash         TEXT NOT NULL,
    UNIQUE (session_uid, uid)
);
CREATE INDEX messages_ord ON messages(session_uid, ord);

-- External-content FTS5 over the searchable message columns.
CREATE VIRTUAL TABLE messages_fts USING fts5(
    text, tool_names, tool_io,
    content='messages', content_rowid='id',
    tokenize='unicode61 remove_diacritics 2'
);
-- +goose StatementBegin
CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
    INSERT INTO messages_fts(rowid, text, tool_names, tool_io) VALUES (new.id, new.text, new.tool_names, new.tool_io);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, text, tool_names, tool_io) VALUES ('delete', old.id, old.text, old.tool_names, old.tool_io);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_au AFTER UPDATE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, text, tool_names, tool_io) VALUES ('delete', old.id, old.text, old.tool_names, old.tool_io);
    INSERT INTO messages_fts(rowid, text, tool_names, tool_io) VALUES (new.id, new.text, new.tool_names, new.tool_io);
END;
-- +goose StatementEnd

-- Session titles are searchable too.
CREATE VIRTUAL TABLE sessions_fts USING fts5(
    title, content='sessions', content_rowid='id',
    tokenize='unicode61 remove_diacritics 2'
);
-- +goose StatementBegin
CREATE TRIGGER sessions_ai AFTER INSERT ON sessions BEGIN
    INSERT INTO sessions_fts(rowid, title) VALUES (new.id, new.title);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER sessions_ad AFTER DELETE ON sessions BEGIN
    INSERT INTO sessions_fts(sessions_fts, rowid, title) VALUES ('delete', old.id, old.title);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER sessions_au AFTER UPDATE OF title ON sessions BEGIN
    INSERT INTO sessions_fts(sessions_fts, rowid, title) VALUES ('delete', old.id, old.title);
    INSERT INTO sessions_fts(rowid, title) VALUES (new.id, new.title);
END;
-- +goose StatementEnd

-- Per-source adapter state for sessions this host ingests.
CREATE TABLE ingest_state (
    source_id   TEXT NOT NULL,
    native_id   TEXT NOT NULL,
    session_uid TEXT NOT NULL,
    revision    TEXT NOT NULL DEFAULT '',
    checkpoint  TEXT NOT NULL DEFAULT '',
    out_of_scope INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, native_id)
);

-- Records waiting to be pushed. seq is local order only.
CREATE TABLE outbox (
    seq          INTEGER PRIMARY KEY AUTOINCREMENT,
    id           TEXT NOT NULL UNIQUE,
    kind         TEXT NOT NULL,
    session_uid  TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    part         INTEGER NOT NULL DEFAULT 0,
    parts        INTEGER NOT NULL DEFAULT 0,
    payload      BLOB NOT NULL,
    created_at   INTEGER NOT NULL
);

CREATE TABLE sync_state (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE forgotten (
    session_uid TEXT PRIMARY KEY,
    at          INTEGER NOT NULL
);

-- +goose Down
DROP TABLE forgotten;
DROP TABLE sync_state;
DROP TABLE outbox;
DROP TABLE ingest_state;
DROP TABLE sessions_fts;
DROP TABLE messages_fts;
DROP TABLE messages;
DROP TABLE sessions;
DROP TABLE hosts;
