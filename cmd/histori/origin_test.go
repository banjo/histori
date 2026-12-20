package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestOriginE2E: after syncing, each machine marks its own sessions local
// (JSON local, "(here)" in listings, "(this machine)" in show) and
// --origin narrows to them or to the other machine's.
func TestOriginE2E(t *testing.T) {
	s := newTestServer(t)
	a, b := newMachine(t, "hermesbox"), newMachine(t, "laptop")
	a.withHermes()
	b.withOpencode("v2_inline")
	a.must("ingest")
	b.must("ingest")
	pair(t, s, a, b)
	a.must("sync")
	b.must("sync")

	type row struct {
		UID      string `json:"uid"`
		HostName string `json:"host_name"`
		Local    *bool  `json:"local"`
	}
	list := func(args ...string) []row {
		t.Helper()
		var out []row
		if err := json.Unmarshal([]byte(b.must(append([]string{"list", "--json", "--all"}, args...)...)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := list()
	var own, other string
	for _, r := range all {
		if r.Local == nil {
			t.Fatalf("no local key: %+v", r)
		}
		if *r.Local != (r.HostName == "laptop") {
			t.Fatalf("local wrong: %+v", r)
		}
		if *r.Local {
			own = r.UID
		} else {
			other = r.UID
		}
	}
	if own == "" || other == "" {
		t.Fatalf("want sessions of both machines: %+v", all)
	}
	local, remote := list("--origin", "local"), list("--origin", "remote")
	if len(local)+len(remote) != len(all) || len(local) == 0 || len(remote) == 0 {
		t.Fatalf("local %d + remote %d != %d", len(local), len(remote), len(all))
	}
	for _, r := range local {
		if !*r.Local {
			t.Errorf("--origin local listed %+v", r)
		}
	}
	for _, r := range remote {
		if *r.Local {
			t.Errorf("--origin remote listed %+v", r)
		}
	}
	var hits []struct {
		Local *bool `json:"local"`
	}
	if err := json.Unmarshal([]byte(b.must("search", "--json", "--origin", "remote", "atuin")), &hits); err != nil || len(hits) == 0 {
		t.Fatalf("search: %v %d", err, len(hits))
	}
	for _, h := range hits {
		if h.Local == nil || *h.Local {
			t.Errorf("search --origin remote hit: %+v", h)
		}
	}

	text := b.must("list", "--all")
	if !strings.Contains(text, "laptop (here)") || strings.Contains(text, "hermesbox (here)") {
		t.Errorf("list text:\n%s", text)
	}
	if out := b.must("show", own); !strings.Contains(out, ") (this machine)\n") {
		t.Errorf("show own:\n%s", out)
	}
	if out := b.must("show", other); strings.Contains(out, "(this machine)") {
		t.Errorf("show other:\n%s", out)
	}
	var shown struct {
		Session struct {
			Local *bool `json:"local"`
		} `json:"session"`
	}
	if err := json.Unmarshal([]byte(b.must("show", "--json", own)), &shown); err != nil || shown.Session.Local == nil || !*shown.Session.Local {
		t.Errorf("show --json local: %v %+v", err, shown)
	}
	if out := b.must("list", "--help"); !strings.Contains(out, "(here)") || !strings.Contains(out, "--origin") {
		t.Errorf("list --help does not explain (here):\n%s", out)
	}

	// A wrong value fails like an unknown flag (usage error, exit 1).
	_, unknown, unknownCode := b.run("", "list", "--no-such-flag")
	if unknownCode != 1 || !strings.HasPrefix(unknown, "error: ") {
		t.Fatalf("unknown flag: exit %d %s", unknownCode, unknown)
	}
	for _, cmd := range [][]string{{"list"}, {"search", "x"}, {"stats"}, {"resume"}, {"browse"}} {
		out, errOut, code := b.run("", append(cmd, "--origin", "bogus")...)
		if code != 1 || out != "" || !strings.Contains(errOut, "local") || !strings.Contains(errOut, "remote") {
			t.Errorf("%v --origin bogus: exit %d\n%s%s", cmd, code, out, errOut)
		}
	}
}
