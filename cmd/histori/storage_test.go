package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/index"
)

// synthHome generates a synthetic Hermes store under dir.
func synthHome(t *testing.T, dir string, o hermestest.Synthetic) (string, int) {
	t.Helper()
	home := filepath.Join(dir, "hermes")
	db, err := hermestest.Create(filepath.Join(home, "state.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	n, err := hermestest.Generate(db, o)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	return home, n
}

// noPolicy stores every tool like before the per-tool policy: clip at
// 64 KiB, outputs indexed.
const noPolicy = `[adapters.hermes.tools."*"]
input = "clip:65536"
output = "clip:65536"
index_output = true
`

type measured struct {
	st     index.StorageStats
	ingest time.Duration
}

// measure ingests home into a fresh data dir with the extra config and
// returns histori stats.
func measure(t *testing.T, dir, home, extra string) measured {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfg, []byte("host_name = \"synth\"\n[adapters.hermes]\nhome = \""+home+"\"\n[adapters.opencode]\nenabled = false\n"+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	// Never fall back to the real stores of the machine running the test.
	t.Setenv("HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("OPENCODE_DB", filepath.Join(dir, "no-opencode.db"))
	t.Setenv("HERMES_HOME", home)
	t.Setenv("HISTORI_DATA", filepath.Join(dir, "data"))
	t.Setenv("HISTORI_KEYRING", "file")
	t.Setenv("HISTORI_CONFIG_DIR", dir)
	var out, errOut bytes.Buffer
	start := time.Now()
	if code := run([]string{"--config", cfg, "ingest"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("ingest: %s", errOut.String())
	}
	took := time.Since(start)
	out.Reset()
	if code := run([]string{"--config", cfg, "stats", "--json", "--top", "0"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("stats: %s", errOut.String())
	}
	var st index.StorageStats
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return measured{st, took}
}

func field(st index.StorageStats, role, f string) int64 {
	var n int64
	for _, fb := range st.Fields {
		if (role == "" || fb.Role == role) && fb.Field == f {
			n += fb.Bytes
		}
	}
	return n
}

func table(st index.StorageStats, name string) int64 {
	for _, tb := range st.Tables {
		if tb.Name == name {
			return tb.Bytes
		}
	}
	return 0
}

// TestSyntheticPolicyReduces: on a small synthetic store the built-in
// policy stores and indexes much less than storing every tool in full.
func TestSyntheticPolicyReduces(t *testing.T) {
	if raceEnabled {
		t.Skip("storage measurement, no concurrency; ~20x slower under -race (CI runs it without)")
	}
	dir := t.TempDir()
	home, n := synthHome(t, dir, hermestest.Synthetic{Sessions: 24, TurnsPerSession: 5, Seed: 7})
	full := measure(t, filepath.Join(dir, "full"), home, noPolicy)
	def := measure(t, filepath.Join(dir, "def"), home, "")
	if full.st.Messages < int64(n)*9/10 || def.st.Messages != full.st.Messages || def.st.Sessions != 24 {
		t.Fatalf("messages %d/%d, generated %d (sessions %d)", full.st.Messages, def.st.Messages, n, def.st.Sessions)
	}
	toolFull, toolDef := field(full.st, "tool", "text"), field(def.st, "tool", "text")
	if toolDef*100 > toolFull*65 {
		t.Errorf("tool output %d -> %d: less than 35%% smaller", toolFull, toolDef)
	}
	if def.st.FTSBytes*2 > full.st.FTSBytes {
		t.Errorf("fts %d -> %d: less than halved", full.st.FTSBytes, def.st.FTSBytes)
	}
	if callsFull, callsDef := field(full.st, "", "tool_calls"), field(def.st, "", "tool_calls"); callsDef >= callsFull {
		t.Errorf("tool_calls %d -> %d: write_file not summarized", callsFull, callsDef)
	}
	if def.st.FileBytes >= full.st.FileBytes {
		t.Errorf("index %d -> %d", full.st.FileBytes, def.st.FileBytes)
	}
}

// TestSyntheticStorageReport prints the before/after table for
// docs/storage.md on the full-size synthetic store. It runs only with
// HISTORI_SYNTH_REPORT=<dir> (the generated state.db is kept there, so an
// older binary can be measured on the same data).
func TestSyntheticStorageReport(t *testing.T) {
	dir := os.Getenv("HISTORI_SYNTH_REPORT")
	if dir == "" {
		t.Skip("set HISTORI_SYNTH_REPORT=<dir> to run")
	}
	o := hermestest.DefaultSynthetic
	if s := os.Getenv("HISTORI_SYNTH_SESSIONS"); s != "" {
		o.Sessions, _ = strconv.Atoi(s)
	}
	home := filepath.Join(dir, "hermes")
	n := 0
	if _, err := os.Stat(filepath.Join(home, "state.db")); err != nil {
		home, n = synthHome(t, dir, o)
	}
	full := measure(t, filepath.Join(dir, "full"), home, noPolicy)
	def := measure(t, filepath.Join(dir, "def"), home, "")
	mb := func(v int64) string { return fmt.Sprintf("%.1f", float64(v)/(1<<20)) }
	red := func(a, b int64) string {
		if a == 0 {
			return "-"
		}
		return fmt.Sprintf("%.0f%%", 100*(1-float64(b)/float64(a)))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "generated %d messages, %d sessions\n\n", max(n, int(def.st.Messages)), def.st.Sessions)
	fmt.Fprintln(&b, "| MB | no policy | defaults | reduction |")
	fmt.Fprintln(&b, "|---|---:|---:|---:|")
	rows := []struct {
		name string
		a, b int64
	}{
		{"index.db", full.st.FileBytes, def.st.FileBytes},
		{"messages table", table(full.st, "messages"), table(def.st, "messages")},
		{"FTS (all fts tables)", full.st.FTSBytes, def.st.FTSBytes},
		{"outbox", full.st.OutboxBytes, def.st.OutboxBytes},
		{"tool output (role=tool text)", field(full.st, "tool", "text"), field(def.st, "tool", "text")},
		{"tool_calls JSON", field(full.st, "", "tool_calls"), field(def.st, "", "tool_calls")},
		{"reasoning", field(full.st, "", "reasoning"), field(def.st, "", "reasoning")},
		{"assistant + user text", field(full.st, "assistant", "text") + field(full.st, "user", "text"),
			field(def.st, "assistant", "text") + field(def.st, "user", "text")},
	}
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", r.name, mb(r.a), mb(r.b), red(r.a, r.b))
	}
	fmt.Fprintf(&b, "\ningest: no policy %s, defaults %s\n\n", full.ingest.Round(time.Millisecond), def.ingest.Round(time.Millisecond))
	fmt.Fprintln(&b, "| tool | calls | output no policy | output defaults | input no policy | input defaults |")
	fmt.Fprintln(&b, "|---|---:|---:|---:|---:|---:|")
	byName := map[string]index.ToolBytes{}
	for _, tb := range def.st.Tools {
		byName[tb.Name] = tb
	}
	for _, tb := range full.st.Tools {
		d := byName[tb.Name]
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s |\n", tb.Name, tb.Calls, mb(tb.Output), mb(d.Output), mb(tb.Input), mb(d.Input))
	}
	t.Log("\n" + b.String())
	os.WriteFile(filepath.Join(dir, "report.md"), []byte(b.String()), 0o644)
}
