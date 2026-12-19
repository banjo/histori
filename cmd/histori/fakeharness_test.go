package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
)

// The fake harness programs testscript puts on PATH as opencode and
// hermes. They answer --version and append every other call (argv, cwd,
// selected env) as one JSON line to $FAKE_LOG. $FAKE_EXIT sets the exit
// code of a launch.

type fakeCall struct {
	Prog string   `json:"prog"`
	Args []string `json:"args"`
	Dir  string   `json:"dir"`
	Home string   `json:"hermes_home,omitempty"`
}

func fakeLog(prog string) {
	dir, _ := os.Getwd()
	b, _ := json.Marshal(fakeCall{Prog: prog, Args: os.Args[1:], Dir: dir, Home: os.Getenv("HERMES_HOME")})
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
	fakeLog("opencode")
	fakeExit()
}

func fakeHermes() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("Hermes Agent v0.0-test")
		os.Exit(0)
	}
	fakeLog("hermes")
	fakeExit()
}
