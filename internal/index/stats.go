package index

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

// TableSize is the on-disk size of one table or index.
type TableSize struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// FieldBytes is the stored size of one message field for one role.
type FieldBytes struct {
	Role  string `json:"role"`
	Field string `json:"field"`
	Bytes int64  `json:"bytes"`
}

// ToolBytes is the stored size of one tool's inputs and outputs.
type ToolBytes struct {
	Name   string `json:"name"`
	Calls  int64  `json:"calls"`
	Input  int64  `json:"input_bytes"`
	Output int64  `json:"output_bytes"`
}

// Total is input plus output.
func (t ToolBytes) Total() int64 { return t.Input + t.Output }

// StorageStats describes where the bytes of an index go.
type StorageStats struct {
	FileBytes int64 `json:"file_bytes"`
	// SizeSource is "dbstat" when table sizes are page sizes, "length"
	// when they are summed column lengths (dbstat unavailable).
	SizeSource   string       `json:"size_source"`
	Tables       []TableSize  `json:"tables"`
	FTSBytes     int64        `json:"fts_bytes"`
	OutboxBytes  int64        `json:"outbox_bytes"`
	OutboxCount  int64        `json:"outbox_count"`
	Sessions     int64        `json:"sessions"`
	Messages     int64        `json:"messages"`
	Fields       []FieldBytes `json:"fields"`
	Tools        []ToolBytes  `json:"tools"`
	ToolsOmitted int          `json:"tools_omitted,omitempty"`
}

// Stats measures the index. topTools limits the tool list (<= 0: all).
func (x *Index) Stats(ctx context.Context, topTools int) (StorageStats, error) {
	var st StorageStats
	if err := x.db.QueryRowContext(ctx, `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`).Scan(&st.FileBytes); err != nil {
		return st, err
	}
	tables, err := x.dbstat(ctx)
	if err == nil {
		st.SizeSource = "dbstat"
	} else if tables, err = x.lengthSizes(ctx); err == nil {
		st.SizeSource = "length"
	} else {
		return st, err
	}
	sort.Slice(tables, func(i, j int) bool {
		if tables[i].Bytes != tables[j].Bytes {
			return tables[i].Bytes > tables[j].Bytes
		}
		return tables[i].Name < tables[j].Name
	})
	st.Tables = tables
	for _, t := range tables {
		if strings.HasPrefix(t.Name, "messages_fts") || strings.HasPrefix(t.Name, "sessions_fts") {
			st.FTSBytes += t.Bytes
		}
	}
	for _, q := range []struct {
		dst *int64
		sql string
	}{
		{&st.Sessions, `SELECT count(*) FROM sessions`},
		{&st.Messages, `SELECT count(*) FROM messages`},
		{&st.OutboxCount, `SELECT count(*) FROM outbox`},
	} {
		if err := x.db.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return st, err
		}
	}
	st.OutboxBytes = tableBytes(tables, "outbox")
	if st.Fields, err = x.fieldBytes(ctx); err != nil {
		return st, err
	}
	if st.Tools, err = x.toolBytes(ctx); err != nil {
		return st, err
	}
	if topTools > 0 && len(st.Tools) > topTools {
		st.ToolsOmitted = len(st.Tools) - topTools
		st.Tools = st.Tools[:topTools]
	}
	return st, nil
}

func tableBytes(tables []TableSize, name string) int64 {
	for _, t := range tables {
		if t.Name == name {
			return t.Bytes
		}
	}
	return 0
}

// dbstat sums page sizes per table; indexes count towards their table
// (sqlite_autoindex_* and named indexes are reported under the table).
func (x *Index) dbstat(ctx context.Context) ([]TableSize, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT COALESCE(m.tbl_name, d.name), SUM(d.pgsize)
		FROM dbstat d LEFT JOIN sqlite_schema m ON m.name = d.name
		GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	return scanSizes(rows)
}

// lengthSizes approximates table sizes from column lengths.
func (x *Index) lengthSizes(ctx context.Context) ([]TableSize, error) {
	names, err := x.sessionUIDs(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		AND sql NOT LIKE 'CREATE VIRTUAL TABLE%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var out []TableSize
	for _, n := range names {
		cols, err := x.sessionUIDs(ctx, `SELECT name FROM pragma_table_info(?)`, n)
		if err != nil {
			return nil, err
		}
		if len(cols) == 0 {
			continue
		}
		parts := make([]string, len(cols))
		for i, c := range cols {
			parts[i] = `COALESCE(length(CAST("` + c + `" AS BLOB)), 0)`
		}
		var b sql.NullInt64
		q := `SELECT SUM(` + strings.Join(parts, " + ") + `) FROM "` + n + `"`
		if err := x.db.QueryRowContext(ctx, q).Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, TableSize{Name: n, Bytes: b.Int64})
	}
	return out, nil
}

func scanSizes(rows *sql.Rows) ([]TableSize, error) {
	defer rows.Close()
	var out []TableSize
	for rows.Next() {
		var t TableSize
		if err := rows.Scan(&t.Name, &t.Bytes); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// messageFields are the stored message columns measured per role.
var messageFields = []string{"text", "reasoning", "tool_calls", "tool_io"}

func (x *Index) fieldBytes(ctx context.Context) ([]FieldBytes, error) {
	have, err := x.sessionUIDs(ctx, `SELECT name FROM pragma_table_info('messages')`)
	if err != nil {
		return nil, err
	}
	var sums []string
	var fields []string
	for _, f := range messageFields {
		for _, h := range have {
			if h == f {
				fields = append(fields, f)
				sums = append(sums, `SUM(length(CAST(`+f+` AS BLOB)))`)
			}
		}
	}
	rows, err := x.db.QueryContext(ctx, `SELECT role, `+strings.Join(sums, ", ")+` FROM messages GROUP BY role ORDER BY role`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FieldBytes
	for rows.Next() {
		var role string
		vals := make([]sql.NullInt64, len(fields))
		dst := []any{&role}
		for i := range vals {
			dst = append(dst, &vals[i])
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, err
		}
		for i, f := range fields {
			out = append(out, FieldBytes{Role: role, Field: f, Bytes: vals[i].Int64})
		}
	}
	return out, rows.Err()
}

// toolBytes sums tool-call inputs and outputs per tool name: inputs and
// inline outputs from tool_calls JSON, plus role=tool message text.
func (x *Index) toolBytes(ctx context.Context) ([]ToolBytes, error) {
	by := map[string]*ToolBytes{}
	get := func(n string) *ToolBytes {
		if n == "" {
			n = "(unknown)"
		}
		if by[n] == nil {
			by[n] = &ToolBytes{Name: n}
		}
		return by[n]
	}
	rows, err := x.db.QueryContext(ctx, `SELECT COALESCE(json_extract(j.value, '$.name'), ''), count(*),
		SUM(COALESCE(length(CAST(json_extract(j.value, '$.input') AS BLOB)), 0)),
		SUM(COALESCE(length(CAST(json_extract(j.value, '$.output') AS BLOB)), 0))
		FROM messages m, json_each(m.tool_calls) j WHERE m.tool_calls != '' GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n string
		var c, in, out int64
		if err := rows.Scan(&n, &c, &in, &out); err != nil {
			rows.Close()
			return nil, err
		}
		t := get(n)
		t.Calls += c
		t.Input += in
		t.Output += out
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Tool messages without a tool_name take it from the paired call.
	rows, err = x.db.QueryContext(ctx, `SELECT COALESCE(NULLIF(m.tool_name, ''), (SELECT json_extract(j.value, '$.name')
		FROM messages a, json_each(a.tool_calls) j WHERE a.session_uid = m.session_uid AND a.tool_calls != ''
		AND json_extract(j.value, '$.id') = m.tool_call_id LIMIT 1), ''), SUM(length(CAST(m.text AS BLOB)))
		FROM messages m WHERE m.role = 'tool' GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		var b int64
		if err := rows.Scan(&n, &b); err != nil {
			return nil, err
		}
		get(n).Output += b
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ToolBytes, 0, len(by))
	for _, t := range by {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total() != out[j].Total() {
			return out[i].Total() > out[j].Total()
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
