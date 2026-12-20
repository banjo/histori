package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/banjo/histori/internal/adapter/opencode/opencodetest"
)

// The fake harness programs testscript puts on PATH as opencode and
// hermes. They answer --version ($FAKE_OC_VERSION) and append every
// other call (argv, cwd, selected env) as one JSON line to $FAKE_LOG.
// $FAKE_EXIT sets the exit code of a launch. The fake opencode imports
// like the real one: `session import --directory D F` (v2) or `import F`
// (v1) stores F in $OPENCODE_DB and prints "Imported session: <id>".

type fakeCall struct {
	Prog string   `json:"prog"`
	Args []string `json:"args"`
	Dir  string   `json:"dir"`
	Home string   `json:"hermes_home,omitempty"`
	// FileMode is the mode of an imported file while the import runs.
	FileMode string `json:"file_mode,omitempty"`
}

func fakeLog(prog, file string) {
	dir, _ := os.Getwd()
	c := fakeCall{Prog: prog, Args: os.Args[1:], Dir: dir, Home: os.Getenv("HERMES_HOME")}
	if file != "" {
		if st, err := os.Stat(file); err == nil {
			c.FileMode = st.Mode().String()
		}
	}
	b, _ := json.Marshal(c)
	if p := os.Getenv("FAKE_LOG"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintln(f, string(b))
			f.Close()
		}
	}
}

func fakeExit() {
	code, _ := strconv.Atoi(os.Getenv("FAKE_EXIT"))
	os.Exit(code)
}

func fakeOpencode() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		v := os.Getenv("FAKE_OC_VERSION")
		if v == "" {
			v = "opencode v2.3.0"
		}
		fmt.Println(v)
		os.Exit(0)
	}
	rest := slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--standalone" })
	switch {
	case len(rest) == 5 && rest[0] == "session" && rest[1] == "import" && rest[2] == "--directory":
		fakeLog("opencode", rest[4])
		fakeImport(rest[4], rest[3], false)
	case len(rest) == 2 && rest[0] == "import":
		fakeLog("opencode", rest[1])
		dir, _ := os.Getwd()
		fakeImport(rest[1], dir, true)
	}
	fakeLog("opencode", "")
	fakeExit()
}

func fakeImport(file, dir string, v1 bool) {
	doc, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	path := os.Getenv("OPENCODE_DB")
	var db *sql.DB
	if _, err := os.Stat(path); err != nil {
		db, err = opencodetest.Create(path, "v2_schema.sql")
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
	} else if db, err = sql.Open("sqlite", "file:"+path); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	defer db.Close()
	var id string
	if v1 {
		id, err = opencodetest.ImportV1(db, doc)
	} else {
		id, err = opencodetest.ImportV2(db, doc, dir)
	}
	if err != nil {
		// Like opencode: a duplicate is reported on stderr with exit 0.
		fmt.Fprintln(os.Stderr, err)
		os.Exit(0)
	}
	fmt.Println("Imported session: " + id)
	os.Exit(0)
}

func fakeHermes() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("Hermes Agent v0.0-test")
		os.Exit(0)
	}
	fakeLog("hermes", "")
	fakeExit()
}
