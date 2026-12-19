-- Push policy state ([sync] push and rules, see internal/pushpolicy).
-- sessions.withheld: 0 = syncs, 1 = withheld by policy (never queued),
-- 2 = unpushed (tombstoned on the server; never pushed again). Withheld
-- is sticky: only `histori sync backfill` releases a session.
-- sessions.pushed: the server has, or had, this session.
-- forgotten.local_only: the session never left this machine, so
-- forgetting it sends (and re-keying re-sends) no tombstone.
-- A machine that ever synced may have pushed anything: its existing
-- sessions count as pushed.

-- +goose Up
ALTER TABLE sessions ADD COLUMN withheld INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN pushed INTEGER NOT NULL DEFAULT 0;
ALTER TABLE forgotten ADD COLUMN local_only INTEGER NOT NULL DEFAULT 0;
UPDATE sessions SET pushed = 1
    WHERE EXISTS (SELECT 1 FROM sync_state WHERE key IN ('last_sync', 'host_seq', 'pull_cursor'));
