-- The outbox no longer stores record payloads (they duplicated the
-- messages, gzip'd): a row is only the record's identity, and the payload
-- is rebuilt from messages when it is pushed. ords lists the message
-- ordinals of an append record ("3,5-9"), in record order.
-- Pending rows from version 3 lose their payload; they are marked stale
-- (empty content_hash), which makes the push resend their session as one
-- fresh replace record set.

-- +goose Up
CREATE TABLE outbox_new (
    seq          INTEGER PRIMARY KEY AUTOINCREMENT,
    id           TEXT NOT NULL UNIQUE,
    kind         TEXT NOT NULL,
    session_uid  TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    part         INTEGER NOT NULL DEFAULT 0,
    parts        INTEGER NOT NULL DEFAULT 0,
    ords         TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL
);
INSERT INTO outbox_new (seq, id, kind, session_uid, content_hash, part, parts, created_at)
    SELECT seq, id, kind, session_uid, CASE kind WHEN 'session.forget' THEN content_hash ELSE '' END, part, parts, created_at
    FROM outbox ORDER BY seq;
DROP TABLE outbox;
ALTER TABLE outbox_new RENAME TO outbox;
CREATE INDEX outbox_session ON outbox(session_uid);
