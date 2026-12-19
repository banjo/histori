package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// configSandbox points every config and data location at a temp dir.
func configSandbox(t *testing.T) (cfgPath string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("HISTORI_CONFIG", "")
	t.Setenv("HISTORI_CONFIG_DIR", "")
	t.Setenv("HISTORI_DATA", "")
	t.Setenv("HISTORI_SERVER_URL", "")
	t.Setenv("HISTORI_KEYRING", "file")
	t.Setenv("HERMES_HOME", filepath.Join(home, "hermes"))
	t.Setenv("OPENCODE_DB", filepath.Join(home, "opencode.db"))
	return filepath.Join(home, ".config", "histori", "config.toml")
}

func fakeTTY(t *testing.T) {
	old := stdinTTY
	stdinTTY = func(io.Reader) bool { return true }
	t.Cleanup(func() { stdinTTY = old })
}

// fakeEditor replaces the editor with one that writes each of texts in
// turn and records how often it ran.
func fakeEditor(t *testing.T, texts ...string) *int {
	t.Helper()
	runs := 0
	old := editorRunner
	editorRunner = func(_ context.Context, editor []string, path string, _ io.Reader, _, _ io.Writer) error {
		if editor[0] != "fake-editor" {
			t.Errorf("editor %v", editor)
		}
		if runs < len(texts) {
			if err := os.WriteFile(path, []byte(texts[runs]), 0o600); err != nil {
				return err
			}
		}
		runs++
		return nil
	}
	t.Cleanup(func() { editorRunner = old })
	t.Setenv("VISUAL", "fake-editor --wait")
	return &runs
}

func TestConfigEdit(t *testing.T) {
	cfgPath := configSandbox(t)
	fakeTTY(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := "# mine\nclip_bytes = 1\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}

	// Invalid, then discard: the file is unchanged.
	runs := fakeEditor(t, "nope = 1\n")
	var out, errOut bytes.Buffer
	if code := run([]string{"config", "edit"}, strings.NewReader("d\n"), &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if b, _ := os.ReadFile(cfgPath); string(b) != orig || *runs != 1 {
		t.Fatalf("file %q runs %d", b, *runs)
	}
	if !strings.Contains(errOut.String(), "not valid") || !strings.Contains(out.String(), "discarded") {
		t.Fatalf("out %q err %q", out.String(), errOut.String())
	}

	// Invalid, re-edit, valid: saved, mode kept.
	valid := "# mine\nclip_bytes = 2\n[adapters.hermes]\ninclude_cron = true\n"
	runs = fakeEditor(t, "[adapters.hermes]\ninclude_crons = true\n", valid)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"config", "edit"}, strings.NewReader("e\n"), &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if b, _ := os.ReadFile(cfgPath); string(b) != valid || *runs != 2 {
		t.Fatalf("file %q runs %d", b, *runs)
	}
	if st, _ := os.Stat(cfgPath); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}

	// Unchanged copy: nothing written.
	fakeEditor(t)
	out.Reset()
	if code := run([]string{"config", "edit"}, strings.NewReader(""), &out, &errOut); code != 0 || !strings.Contains(out.String(), "no changes") {
		t.Fatalf("exit %d out %q", code, out.String())
	}

	// Plain mode refuses like a pipe.
	if code := run([]string{"--plain", "config", "edit"}, strings.NewReader(""), &out, &errOut); code != 1 {
		t.Fatalf("plain: exit %d", code)
	}
}
