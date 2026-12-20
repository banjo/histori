-- Session metadata (see internal/model/meta.go).
-- sessions.git_branch is derived from meta and never written: meta is
-- what syncs, the column only lets --branch use an index. Rows written
-- before this migration get it without a rewrite.
-- ingest_state.meta_version is the adapter metadata mapping version a
-- source session was last read with, on this host only. Sessions below
-- the adapter's current version get their metadata re-read on the next
-- ingest (the metadata backfill); 0 = read before versioning.

-- +goose Up
ALTER TABLE sessions ADD COLUMN git_branch TEXT
    GENERATED ALWAYS AS (COALESCE(json_extract(meta, '$.git_branch'), '')) VIRTUAL;
CREATE INDEX sessions_branch ON sessions(git_branch);
ALTER TABLE ingest_state ADD COLUMN meta_version INTEGER NOT NULL DEFAULT 0;
