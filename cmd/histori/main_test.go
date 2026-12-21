package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/adapter/opencode/opencodetest"
)

func TestMain(m *testing.M) {
	// Tests that need a separate process (a watcher on another
	// "machine") re-run this binary as the CLI.
	if os.Getenv("HISTORI_TEST_RUN_MAIN") == "1" {
		os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	testscript.Main(m, map[string]func(){
		"histori":  func() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) },
		"opencode": fakeOpencode,
		"hermes":   fakeHermes,
	})
}

// TestScripts runs the CLI scripts in testdata/script.
func TestScripts(t *testing.T) {
	testscript.Run(t, testscript.Params{
		Dir:           "testdata/script",
		UpdateScripts: os.Getenv("HISTORI_UPDATE_SCRIPTS") != "",
		Setup: func(e *testscript.Env) error {
			home := filepath.Join(e.WorkDir, "home")
			e.Setenv("HOME", home)
			e.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			e.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
			e.Setenv("HERMES_HOME", "")
			e.Setenv("OPENCODE_DB", "")
			e.Setenv("CLAUDE_CONFIG_DIR", "")
			e.Setenv("PI_CODING_AGENT_DIR", "")
			e.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
			e.Setenv("TZ", "UTC")
			e.Setenv("HISTORI_KEYRING", "file")
			// Nothing in a script may reach GitHub: a closed port.
			e.Setenv("HISTORI_UPGRADE_URL", "http://127.0.0.1:1")
			return os.MkdirAll(home, 0o755)
		},
		Cmds: map[string]func(*testscript.TestScript, bool, []string){
			"mkhermes":   cmdMkhermes,
			"mkopencode": cmdMkopencode,
			"hermesmsg":  cmdHermesmsg,
		},
	})
}

// mkhermes DIR builds a seeded Hermes home with state.db under DIR.
func cmdMkhermes(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: mkhermes DIR")
	}
	db, err := hermestest.Create(filepath.Join(ts.MkAbs(args[0]), "state.db"), true)
	ts.Check(err)
	ts.Check(db.Close())
}

// mkopencode PATH LAYOUT builds an opencode.db (v1, v2_inline, v2_parts).
func cmdMkopencode(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 2 {
		ts.Fatalf("usage: mkopencode PATH LAYOUT")
	}
	files, ok := opencodetest.Layouts[args[1]]
	if !ok {
		ts.Fatalf("unknown layout %s", args[1])
	}
	db, err := opencodetest.Create(ts.MkAbs(args[0]), files...)
	ts.Check(err)
	ts.Check(db.Close())
}

// hermesmsg DIR SESSION UID TEXT TS appends a message as the gateway would.
func cmdHermesmsg(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 5 {
		ts.Fatalf("usage: hermesmsg DIR SESSION UID TEXT TS")
	}
	tsec, err := strconv.ParseFloat(args[4], 64)
	ts.Check(err)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(ts.MkAbs(args[0]), "state.db"))
	ts.Check(err)
	defer db.Close()
	ts.Check(hermestest.AddMessage(db, args[1], args[2], "user", args[3], tsec))
}
