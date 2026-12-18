-- Tool output is no longer full-text indexed unless the tool's policy says
-- index_output = true (default false, as in Atuin); reasoning is indexed
-- (a "[reasoning omitted by policy: …]" marker is not). Existing rows
-- get the default flags; `histori ingest --rebuild` re-applies the
-- configured policy.

-- +goose Up
DROP TRIGGER messages_ai;
DROP TRIGGER messages_bd;
DROP TRIGGER messages_bu;
DROP TRIGGER messages_au;
DROP TABLE messages_fts;
DROP VIEW messages_fts_src;

-- Text of tool messages (their output) off; per call keep the input flag,
-- output off.
UPDATE messages SET fts = (CASE role WHEN 'tool' THEN '0' ELSE '1' END) || COALESCE((
    WITH RECURSIVE k(i) AS (
        SELECT 0 WHERE length(messages.fts) > 1
        UNION ALL SELECT i + 1 FROM k WHERE i + 1 < (length(messages.fts) - 1) / 2)
    SELECT group_concat(substr(messages.fts, 2 + 2 * i, 1) || '0', '') FROM (SELECT i FROM k ORDER BY i)), '');

CREATE VIEW messages_fts_src AS
SELECT m.id AS id,
    CASE WHEN substr(m.fts, 1, 1) = '0' THEN '' ELSE m.text END AS text,
    CASE WHEN m.reasoning LIKE '[reasoning omitted by policy: %' THEN '' ELSE m.reasoning END AS reasoning,
    m.tool_names AS tool_names,
    -- Inputs and outputs of the indexed tool calls in call order. (A
    -- recursive CTE, not json_each: FTS5 reads the view schema-qualified,
    -- where table-valued functions fail.)
    COALESCE((WITH RECURSIVE k(i) AS (
            SELECT 0 WHERE m.tool_calls != ''
            UNION ALL SELECT i + 1 FROM k WHERE i + 1 < 2 * json_array_length(m.tool_calls))
        SELECT group_concat(v, char(10)) FROM (
            SELECT json_extract(m.tool_calls, '$[' || (i / 2) || '].' || CASE i % 2 WHEN 0 THEN 'input' ELSE 'output' END) AS v
            FROM k WHERE substr(m.fts, 2 + i, 1) = '1' ORDER BY i)
        WHERE v IS NOT NULL AND v != ''), '') AS tool_io
FROM messages m;

CREATE VIRTUAL TABLE messages_fts USING fts5(
    text, reasoning, tool_names, tool_io,
    content='messages_fts_src', content_rowid='id',
    tokenize='unicode61 remove_diacritics 2'
);
-- +goose StatementBegin
CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
    INSERT INTO messages_fts(rowid, text, reasoning, tool_names, tool_io)
        SELECT id, text, reasoning, tool_names, tool_io FROM messages_fts_src WHERE id = new.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_bd BEFORE DELETE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, text, reasoning, tool_names, tool_io)
        SELECT 'delete', id, text, reasoning, tool_names, tool_io FROM messages_fts_src WHERE id = old.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_bu BEFORE UPDATE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, text, reasoning, tool_names, tool_io)
        SELECT 'delete', id, text, reasoning, tool_names, tool_io FROM messages_fts_src WHERE id = old.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_au AFTER UPDATE ON messages BEGIN
    INSERT INTO messages_fts(rowid, text, reasoning, tool_names, tool_io)
        SELECT id, text, reasoning, tool_names, tool_io FROM messages_fts_src WHERE id = new.id;
END;
-- +goose StatementEnd
INSERT INTO messages_fts(messages_fts) VALUES ('rebuild');
