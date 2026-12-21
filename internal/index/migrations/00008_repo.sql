-- sessions.repo is the repo ID from meta (internal/model/meta.go
-- MetaRepo, e.g. github.com/banjo/nota): the same on every machine,
-- unlike git_repo, which is a local path. Like git_branch it is derived
-- and never written, so it lets --repo use an index without a rewrite.

-- +goose Up
ALTER TABLE sessions ADD COLUMN repo TEXT
    GENERATED ALWAYS AS (COALESCE(json_extract(meta, '$.repo'), '')) VIRTUAL;
CREATE INDEX sessions_repo ON sessions(repo);
