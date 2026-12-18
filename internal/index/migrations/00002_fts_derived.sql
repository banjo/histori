-- Drop the stored tool_io duplicate: the FTS text for tool calls is now
-- derived from tool_calls through a view. messages.fts records which parts
-- of a message are indexed (decided by the tool policy at insert time, so
-- the delete of an FTS row always sees the values its insert saw):
--   char 1        '1' index text, '0' do not (tool output in a tool message)
--   char 2+2k     '1' index the input of tool call k
--   char 3+2k     '1' index the output of tool call k

-- +goose Up
DROP TRIGGER messages_ai;
DROP TRIGGER messages_ad;
DROP TRIGGER messages_au;
DROP TABLE messages_fts;

ALTER TABLE messages ADD COLUMN fts TEXT NOT NULL DEFAULT '';
-- Existing rows keep what they had: text, every input and every output.
UPDATE messages SET fts = '1' || CASE WHEN tool_calls = '' THEN '' ELSE replace(printf('%.*c', json_array_length(tool_calls), 'x'), 'x', '11') END;
ALTER TABLE messages DROP COLUMN tool_io;

CREATE VIEW messages_fts_src AS
SELECT m.id AS id,
    CASE WHEN substr(m.fts, 1, 1) = '0' THEN '' ELSE m.text END AS text,
    m.tool_names AS tool_names,
    -- Inputs and outputs of the indexed tool calls in call order, as
    -- tool_io was stored before. (A recursive CTE, not json_each: FTS5
    -- reads the view schema-qualified, where table-valued functions fail.)
    COALESCE((WITH RECURSIVE k(i) AS (
            SELECT 0 WHERE m.tool_calls != ''
            UNION ALL SELECT i + 1 FROM k WHERE i + 1 < 2 * json_array_length(m.tool_calls))
        SELECT group_concat(v, char(10)) FROM (
            SELECT json_extract(m.tool_calls, '$[' || (i / 2) || '].' || CASE i % 2 WHEN 0 THEN 'input' ELSE 'output' END) AS v
            FROM k WHERE substr(m.fts, 2 + i, 1) = '1' ORDER BY i)
        WHERE v IS NOT NULL AND v != ''), '') AS tool_io
FROM messages m;

CREATE VIRTUAL TABLE messages_fts USING fts5(
    text, tool_names, tool_io,
    content='messages_fts_src', content_rowid='id',
    tokenize='unicode61 remove_diacritics 2'
);
-- +goose StatementBegin
CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
    INSERT INTO messages_fts(rowid, text, tool_names, tool_io)
        SELECT id, text, tool_names, tool_io FROM messages_fts_src WHERE id = new.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_bd BEFORE DELETE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, text, tool_names, tool_io)
        SELECT 'delete', id, text, tool_names, tool_io FROM messages_fts_src WHERE id = old.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_bu BEFORE UPDATE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, text, tool_names, tool_io)
        SELECT 'delete', id, text, tool_names, tool_io FROM messages_fts_src WHERE id = old.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_au AFTER UPDATE ON messages BEGIN
    INSERT INTO messages_fts(rowid, text, tool_names, tool_io)
        SELECT id, text, tool_names, tool_io FROM messages_fts_src WHERE id = new.id;
END;
-- +goose StatementEnd
INSERT INTO messages_fts(messages_fts) VALUES ('rebuild');
