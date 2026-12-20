package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
)

// TestMCPStdio drives `histori mcp` over a pipe the way a client does:
// initialize, list tools, search, read.
func TestMCPStdio(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "hermes")
	db, err := hermestest.Create(filepath.Join(home, "state.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte("[adapters.hermes]\nhome = \""+home+"\"\n[adapters.opencode]\nenabled = false\n"), 0o600)
	t.Setenv("HISTORI_DATA", filepath.Join(dir, "data"))
	t.Setenv("HISTORI_CONFIG", cfg)
	var out bytes.Buffer
	if code := run([]string{"ingest"}, strings.NewReader(""), &out, &out); code != 0 {
		t.Fatal(out.String())
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan int, 1)
	go func() { done <- run([]string{"mcp"}, inR, outW, io.Discard); outW.Close() }()
	lines := bufio.NewScanner(outR)
	lines.Buffer(make([]byte, 1<<20), 4<<20)
	rpc := func(req string, wantID bool) string {
		t.Helper()
		if _, err := io.WriteString(inW, req+"\n"); err != nil {
			t.Fatal(err)
		}
		if !wantID {
			return ""
		}
		got := make(chan string, 1)
		go func() {
			if lines.Scan() {
				got <- lines.Text()
			} else {
				got <- ""
			}
		}()
		select {
		case s := <-got:
			return s
		case <-time.After(10 * time.Second):
			t.Fatal("no response")
			return ""
		}
	}
	rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, true)
	rpc(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, false)
	tools := rpc(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`, true)
	for _, n := range []string{"threads_search", "threads_list", "threads_read", "threads_resume"} {
		if !strings.Contains(tools, `"name":"`+n+`"`) {
			t.Fatalf("tools/list missing %s: %s", n, tools)
		}
	}
	res := rpc(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"threads_search","arguments":{"query":"advanced-delegation","platform":"discord"}}}`, true)
	if !strings.Contains(res, "20261218_164033_fb55f6c9") {
		t.Fatalf("search: %s", res)
	}
	res = rpc(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"threads_read","arguments":{"uid":"fb55f6c9","limit":1}}}`, true)
	if !strings.Contains(res, "advanced-delegation flow") || !strings.Contains(res, `\"next_offset\":1`) && !strings.Contains(res, `"next_offset":1`) {
		t.Fatalf("read: %s", res)
	}
	// threads_resume knows this machine (a Hermes session of it opens in
	// place) and the [resume] defaults (opencode, budgeted import).
	res = rpc(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"threads_resume","arguments":{"uid":"fb55f6c9","in":"hermes"}}}`, true)
	if !strings.Contains(res, `\"action\":\"launch\"`) || !strings.Contains(res, `--in hermes`) {
		t.Fatalf("resume in hermes: %s", res)
	}
	res = rpc(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"threads_resume","arguments":{"uid":"fb55f6c9"}}}`, true)
	if !strings.Contains(res, `\"action\":\"import\"`) || !strings.Contains(res, `\"estimate_tokens\":`) {
		t.Fatalf("resume: %s", res)
	}
	inW.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("mcp did not exit on EOF")
	}
}
