-- +goose Up
-- A free-text note on a device token ("work laptop, the M5"), set by the
-- user from the CLI or the web app. Plaintext, like the device name.
ALTER TABLE tokens ADD COLUMN description TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE tokens DROP COLUMN description;
