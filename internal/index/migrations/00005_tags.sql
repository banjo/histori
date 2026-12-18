-- Session tags. sessions.tags is the sorted, space-separated list (what
-- listings print); session_tags is the same set as rows, indexed by tag,
-- for --tag/--any-tag/--not-tag filters. tags_updated_at (unix µs, 0 =
-- never edited) decides conflicting edits from two devices
-- (last-writer-wins). Tags are not full-text indexed.

-- +goose Up
ALTER TABLE sessions ADD COLUMN tags TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN tags_updated_at INTEGER NOT NULL DEFAULT 0;
CREATE TABLE session_tags (
    session_uid TEXT NOT NULL REFERENCES sessions(uid) ON DELETE CASCADE,
    tag         TEXT NOT NULL,
    PRIMARY KEY (session_uid, tag)
) WITHOUT ROWID;
CREATE INDEX session_tags_tag ON session_tags(tag, session_uid);
CREATE INDEX sessions_host ON sessions(host_id);
