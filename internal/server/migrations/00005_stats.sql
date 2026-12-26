-- +goose Up
-- The host a device token pushes as, learned from its pushes, so the web
-- app can put a device name next to a host's counts.
ALTER TABLE tokens ADD COLUMN host_id TEXT NOT NULL DEFAULT '';

-- Which opaque groups (chats) each host pushed to on each UTC day, for the
-- activity charts. Kept for StatsDays days and dropped with the group on a
-- forget; it outlives replaced records, which the record log collects.
CREATE TABLE activity (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day     INTEGER NOT NULL, -- days since 1970-01-01, UTC
    host_id TEXT NOT NULL,
    grp     TEXT NOT NULL,
    PRIMARY KEY (user_id, day, host_id, grp)
) WITHOUT ROWID;
CREATE INDEX activity_grp ON activity(user_id, grp);

-- +goose Down
DROP TABLE activity;
ALTER TABLE tokens DROP COLUMN host_id;
