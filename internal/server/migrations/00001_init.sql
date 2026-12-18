-- +goose Up
-- Every row that holds user data is reachable only through a user_id
-- (the account). Ported from banjo/nota.
CREATE TABLE users (
    id         INTEGER PRIMARY KEY,
    email      TEXT NOT NULL UNIQUE, -- lower case
    created_at INTEGER NOT NULL      -- unix milliseconds
);

CREATE TABLE tokens (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE, -- hex SHA-256 of the token
    device       TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER,
    revoked_at   INTEGER
);
CREATE INDEX tokens_user ON tokens(user_id);

-- +goose Down
DROP TABLE tokens;
DROP TABLE users;
