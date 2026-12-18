-- +goose Up
-- The sealed record log. The server stores ciphertext only; it can see
-- sizes, timing, host ids, opaque group ids and the GC hint (op).
CREATE TABLE accounts (
    user_id     INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    seq         INTEGER NOT NULL DEFAULT 0, -- latest record seq = the pull cursor
    bytes       INTEGER NOT NULL DEFAULT 0, -- stored ciphertext, for the quota
    key_version INTEGER NOT NULL DEFAULT 0  -- current account key version (0 = not set up)
);

CREATE TABLE records (
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    seq         INTEGER NOT NULL,
    id          TEXT NOT NULL,
    host_id     TEXT NOT NULL,
    host_seq    INTEGER NOT NULL,
    grp         TEXT NOT NULL,
    key_version INTEGER NOT NULL,
    op          TEXT NOT NULL, -- append | replace | forget
    nonce       BLOB NOT NULL,
    ct          BLOB NOT NULL,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, seq),
    UNIQUE (user_id, id)
) WITHOUT ROWID;
CREATE INDEX records_grp ON records(user_id, grp, seq);

-- Each host's push resume point; kept when its records are collected.
CREATE TABLE hosts (
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    host_id      TEXT NOT NULL,
    max_host_seq INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (user_id, host_id)
) WITHOUT ROWID;

-- One sealed key check per account key version.
CREATE TABLE keys (
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    version    INTEGER NOT NULL,
    nonce      BLOB NOT NULL,
    check_ct   BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, version)
) WITHOUT ROWID;

-- One-time pairing offers: the account key wrapped under a key derived
-- from the pairing code. Deleted on the first claim or at expiry.
CREATE TABLE pairings (
    id         TEXT PRIMARY KEY, -- HKDF(code, "id"), hex
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    nonce      BLOB NOT NULL,
    wrapped    BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
) WITHOUT ROWID;

-- +goose Down
DROP TABLE pairings;
DROP TABLE keys;
DROP TABLE hosts;
DROP TABLE records;
DROP TABLE accounts;
