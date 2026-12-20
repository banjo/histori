package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/testutil/fakellm"
)

// realOpencode finds the opencode binary for the integration test:
// $HISTORI_TEST_OPENCODE, else opencode on PATH. Without one the test
// skips, saying so even without -v; HISTORI_REQUIRE_OPENCODE=1 makes
// that a failure.
func realOpencode(t *testing.T) string {
	t.Helper()
	p := os.Getenv("HISTORI_TEST_OPENCODE")
	if p == "" {
		p = lookRealPath("opencode")
	}
	if p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	msg := "SKIP TestResumeRealOpencode: opencode not found (set HISTORI_TEST_OPENCODE or put opencode on PATH)"
	if os.Getenv("HISTORI_REQUIRE_OPENCODE") == "1" {
		t.Fatal(msg)
	}
	fmt.Fprintln(os.Stderr, msg)
	t.Skip(msg)
	return ""
}

// lookRealPath finds name on PATH, skipping testscript's fake programs
// (links to this test binary that testscript.Main puts on PATH).
func lookRealPath(name string) string {
	self, _ := os.Executable()
	selfSt, _ := os.Stat(self)
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		p, err := exec.LookPath(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if st, err := os.Stat(p); err == nil && selfSt != nil && os.SameFile(st, selfSt) {
			continue
		}
		return p
	}
	return ""
}

// sandboxRunner runs real commands and fails the test if one would run
// outside the sandbox.
type sandboxRunner struct {
	t    *testing.T
	root string
	cmds []adapter.Command
}

func (r *sandboxRunner) Run(ctx context.Context, c adapter.Command) (string, string, error) {
	for _, k := range []string{"HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		if v := os.Getenv(k); !strings.HasPrefix(v, r.root) {
			r.t.Fatalf("%s=%q outside the sandbox while running %s", k, v, c.String())
		}
	}
	r.cmds = append(r.cmds, c)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return adapter.ExecRunner{}.Run(ctx, c)
}

// TestResumeRealOpencode imports a synthetic Hermes session into a
// sandboxed real opencode (--standalone, private HOME and XDG dirs),
// continues it against a fake model server and checks what the model
// received, in text and in parts mode.
func TestResumeRealOpencode(t *testing.T) {
	bin := realOpencode(t)
	llm := fakellm.New(t)
	m := newMachine(t, "box")
	m.withHermes()
	root := filepath.Dir(m.home)
	for k, v := range map[string]string{
		"XDG_STATE_HOME": filepath.Join(m.home, ".local", "state"),
		"XDG_CACHE_HOME": filepath.Join(m.home, ".cache"),
		// opencode reads OPENCODE_DB too (an empty value breaks its
		// server): both use the sandbox's default path.
		"OPENCODE_DB": filepath.Join(m.home, ".local", "share", "opencode", "opencode.db"),
		"PATH":        filepath.Dir(bin) + string(os.PathListSeparator) + "/usr/bin:/bin",
	} {
		m.env[k] = v
	}
	ocCfg := filepath.Join(m.home, ".config", "opencode")
	if err := os.MkdirAll(ocCfg, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`{"$schema":"https://opencode.ai/config.json","model":"fake/m1","provider":{"fake":{
		"npm":"@ai-sdk/openai-compatible","name":"Fake","options":{"baseURL":%q,"apiKey":"x"},"models":{"m1":{"name":"m1"}}}}}`,
		llm.URL+"/v1")
	if err := os.WriteFile(filepath.Join(ocCfg, "opencode.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(m.home, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := m.run("", "ingest"); code != 0 {
		t.Fatalf("ingest: %s", errOut)
	}
	for k, v := range m.env {
		t.Setenv(k, v)
	}
	runner := &sandboxRunner{t: t, root: root}
	resumeJSON := func(extra ...string) resumePlan {
		t.Helper()
		var out, errOut bytes.Buffer
		a := &app{stdin: strings.NewReader(""), out: &out, errOut: &errOut, run: runner}
		defer a.close()
		root := newRoot(a)
		root.SetArgs(append([]string{"resume", "disc0001", "--standalone", "--yes", "--json", "--cwd", proj}, extra...))
		if err := root.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("resume: %v\n%s", err, errOut.String())
		}
		var p resumePlan
		if err := json.Unmarshal(out.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		t.Logf("resume: %s", strings.TrimSpace(errOut.String()))
		return p
	}
	oc := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		out, errOut, err := runner.Run(ctx, adapter.Command{Path: bin, Args: append([]string{"--standalone"}, args...), Dir: proj})
		if err != nil {
			t.Fatalf("opencode %v: %v\n%s\n%s", args, err, out, errOut)
		}
		return out
	}
	exported := func(id string) int {
		t.Helper()
		var doc struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal([]byte(oc("session", "export", id)), &doc); err != nil {
			t.Fatal(err)
		}
		return len(doc.Messages)
	}

	// Text mode (the default).
	p := resumeJSON()
	if p.Action != "import" || !strings.HasPrefix(p.NativeID, "ses_") || !strings.HasPrefix(p.UID, "opencode/") {
		t.Fatalf("plan %+v", p)
	}
	if db := filepath.Join(m.env["XDG_DATA_HOME"], "opencode", "opencode.db"); !fileExists(db) {
		t.Fatalf("opencode did not use the sandbox database %s", db)
	}
	if n := exported(p.NativeID); n != p.Messages {
		t.Fatalf("opencode kept %d of %d imported messages", n, p.Messages)
	}
	if out, _, code := m.run("", "show", p.NativeID); code != 0 || !strings.Contains(out, "lineage:  resume of hermes/") ||
		!strings.Contains(out, "messages: 0") {
		t.Fatalf("imported session read back as:\n%s", out)
	}
	oc("run", "-s", p.NativeID, "SYNTH-NEXT text")
	msgs, ok := llm.Find("SYNTH-NEXT text")
	if !ok {
		t.Fatal("no model request carried the continuation")
	}
	all := dumpMessages(msgs)
	for _, want := range []string{"user: Kan du installera atuin på hermes?", "assistant: Checking the host first.",
		"⚙ terminal", "assistant: Atuin is installed; threads enabled.", "user: SYNTH-NEXT text", "histori show hermes/"} {
		if !strings.Contains(all, want) {
			t.Errorf("text mode: model request lacks %q:\n%s", want, all)
		}
	}
	if out, _, _ := m.run("", "ingest"); out == "" {
		t.Fatal("ingest printed nothing")
	}
	if out, _, _ := m.run("", "show", p.NativeID); !strings.Contains(out, "SYNTH-NEXT text") || !strings.Contains(out, fakellm.Reply) ||
		strings.Contains(out, "Checking the host first") {
		t.Fatalf("continued session read back as:\n%s", out)
	}

	// Parts mode: the tool call reaches the model as a real tool call.
	p = resumeJSON("--new", "--tools", "parts")
	if n := exported(p.NativeID); n != p.Messages {
		t.Fatalf("parts: opencode kept %d of %d imported messages", n, p.Messages)
	}
	oc("run", "-s", p.NativeID, "SYNTH-NEXT parts")
	msgs, ok = llm.Find("SYNTH-NEXT parts")
	if !ok {
		t.Fatal("no model request carried the parts continuation")
	}
	var call, result bool
	for _, mm := range msgs {
		for _, c := range mm.ToolCalls {
			if c.Function.Name == "shell" && strings.Contains(c.Function.Arguments, "ls /usr/local/bin") {
				call = true
			}
		}
		if mm.Role == "tool" && strings.Contains(mm.Text(), "atuin") {
			result = true
		}
	}
	if !call || !result {
		t.Fatalf("parts mode: tool call %v, tool result %v:\n%s", call, result, dumpMessages(msgs))
	}
	for _, c := range runner.cmds {
		if c.Path != bin {
			t.Errorf("ran %s, not the opencode under test", c.Path)
		}
	}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dumpMessages(msgs []fakellm.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&b, "%s: %s\n", m.Role, m.Text())
		for _, c := range m.ToolCalls {
			fmt.Fprintf(&b, "  tool_call %s %s\n", c.Function.Name, c.Function.Arguments)
		}
	}
	return b.String()
}
