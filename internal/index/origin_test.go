package index

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// originIndex holds one session of this machine (h1) and one of another
// (h2), the remote one a child of the local one.
func originIndex(t *testing.T) (*Index, model.Session, model.Session) {
	t.Helper()
	ctx := context.Background()
	x := open(t)
	here := sess("o1", "cli", "zebra here")
	there := sess("o2", "cli", "zebra there")
	there.HostID, there.HostName = "h2", "laptop"
	there.UID = model.SessionUID(there.Harness, there.HostID, there.Profile, there.NativeID)
	there.Parent = &model.Relation{UID: here.UID, Kind: model.RelChild}
	for _, s := range []model.Session{here, there} {
		c := Change{Session: s, Replace: true, Messages: []model.Message{msg(s.NativeID+"m", model.RoleUser, "zebra crossing", 0)}}
		if _, err := x.Apply(ctx, c, Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	return x, here, there
}

func TestLocalOnReadPaths(t *testing.T) {
	ctx := context.Background()
	x, here, there := originIndex(t)
	want := map[string]bool{here.UID: true, there.UID: false}

	// No host ID set: nothing is local.
	list, err := x.List(ctx, Filter{})
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %v %v", list, err)
	}
	for _, s := range list {
		if s.Local {
			t.Errorf("%s local without a host ID", s.UID)
		}
	}

	x.SetHostID("h1")
	list, _ = x.List(ctx, Filter{})
	for _, s := range list {
		if s.Local != want[s.UID] {
			t.Errorf("List %s: local %v", s.UID, s.Local)
		}
	}
	for uid, w := range want {
		si, err := x.Session(ctx, uid)
		if err != nil || si.Local != w {
			t.Errorf("Session %s: local %v %v", uid, si.Local, err)
		}
	}
	kids, err := x.Children(ctx, here.UID)
	if err != nil || len(kids) != 1 || kids[0].Local {
		t.Errorf("Children: %+v %v", kids, err)
	}
	recent, err := x.Recent(ctx, "hermes/", 10)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent: %v", err)
	}
	for _, s := range recent {
		if s.Local != want[s.UID] {
			t.Errorf("Recent %s: local %v", s.UID, s.Local)
		}
	}
	for _, q := range []string{"crossing", "there"} { // message and title hits
		hits, err := x.Search(ctx, q, Filter{})
		if err != nil || len(hits) == 0 {
			t.Fatalf("search %q: %v %v", q, hits, err)
		}
		for _, h := range hits {
			if h.Local != want[h.SessionUID] {
				t.Errorf("Search %q %s: local %v", q, h.SessionUID, h.Local)
			}
		}
	}
	// JSON outputs always carry the key.
	b, _ := json.Marshal(list[0])
	if !strings.Contains(string(b), `"local":`) {
		t.Errorf("SessionInfo JSON without local: %s", b)
	}
	hits, _ := x.Search(ctx, "crossing", Filter{})
	b, _ = json.Marshal(hits[0])
	if !strings.Contains(string(b), `"local":`) {
		t.Errorf("Hit JSON without local: %s", b)
	}
}

func TestOriginFilter(t *testing.T) {
	ctx := context.Background()
	x, here, there := originIndex(t)
	uids := func(f Filter) []string {
		t.Helper()
		l, err := x.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range l {
			out = append(out, s.UID)
		}
		hits, err := x.Search(ctx, "zebra", f)
		if err != nil || len(hits) != len(out) {
			t.Fatalf("search %+v: %d hits, list %d: %v", f, len(hits), len(out), err)
		}
		return out
	}
	// Without a host ID, local matches nothing and remote everything.
	if got := uids(Filter{Origin: OriginLocal}); len(got) != 0 {
		t.Errorf("local without host ID: %v", got)
	}
	if got := uids(Filter{Origin: OriginRemote}); len(got) != 2 {
		t.Errorf("remote without host ID: %v", got)
	}
	x.SetHostID("h1")
	if got := uids(Filter{Origin: OriginLocal}); len(got) != 1 || got[0] != here.UID {
		t.Errorf("local: %v", got)
	}
	if got := uids(Filter{Origin: OriginRemote}); len(got) != 1 || got[0] != there.UID {
		t.Errorf("remote: %v", got)
	}
	if got := uids(Filter{}); len(got) != 2 {
		t.Errorf("both: %v", got)
	}
	st, err := x.Stats(ctx, &Filter{Origin: OriginLocal}, 0)
	if err != nil || st.Sessions != 1 {
		t.Errorf("stats local: %d %v", st.Sessions, err)
	}
	for _, ok := range []string{"", "local", "remote"} {
		if _, err := ParseOrigin(ok); err != nil {
			t.Errorf("ParseOrigin(%q): %v", ok, err)
		}
	}
	_, err = ParseOrigin("here")
	if err == nil || !strings.Contains(err.Error(), "local") || !strings.Contains(err.Error(), "remote") {
		t.Errorf("ParseOrigin(here): %v", err)
	}
}

// TestLocalNotInRecord: the computed local flag never reaches a record.
func TestLocalNotInRecord(t *testing.T) {
	ctx := context.Background()
	x, here, _ := originIndex(t)
	x.SetHostID("h1")
	si, err := x.Session(ctx, here.UID)
	if err != nil || !si.Local {
		t.Fatalf("%+v %v", si, err)
	}
	s := si.Session
	b, err := record.Encode(record.Payload{Kind: record.KindMeta, SessionUID: s.UID, Session: &s})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := record.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(pl)
	if strings.Contains(string(raw), `"local"`) {
		t.Errorf("record carries local: %s", raw)
	}
}

func TestMetaFilters(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	add := func(native, repo, branch, cwd, mdl string) string {
		s := sess(native, "cli", "zebra "+native)
		s.GitRepo, s.Cwd, s.Model = repo, cwd, mdl
		if branch != "" {
			s.Meta = map[string]string{model.MetaGitBranch: branch}
		}
		c := Change{Session: s, Replace: true, Messages: []model.Message{msg(native+"m", model.RoleUser, "zebra", 0)}}
		if _, err := x.Apply(ctx, c, Origin{}); err != nil {
			t.Fatal(err)
		}
		return native
	}
	add("a", "/home/u/code/histori", "main", "/home/u/code/histori/cmd", "anthropic/claude-opus-4")
	add("b", "/srv/other-histori", "feat/x", "/a/b", "deepseek-flash")
	add("c", "/srv/hist%ri", "", "/a/bc", "GPT-5")
	add("d", "/srv/hist_ri", "main", "/a/b/c", "")
	withID := func(native, path, mdl string) {
		s := sess(native, "cli", "zebra "+native)
		s.GitRepo, s.Model = path, mdl
		s.Meta = map[string]string{model.MetaRepo: "github.com/banjo/nota"}
		c := Change{Session: s, Replace: true, Messages: []model.Message{msg(native+"m", model.RoleUser, "zebra", 0)}}
		if _, err := x.Apply(ctx, c, Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	withID("e", "/Users/u/code/nota-old", "claude-opus-5-5[1m]")
	withID("f", "/root/code/nota", "gaih-claude-opus-5.5")
	names := func(f Filter) string {
		t.Helper()
		l, err := x.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range l {
			out = append(out, s.NativeID)
		}
		slices.Sort(out)
		hits, err := x.Search(ctx, "zebra", f)
		if err != nil || len(hits) != len(out) {
			t.Fatalf("search %+v: %d hits for %d listed (%v)", f, len(hits), len(out), err)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		f    Filter
		want string
	}{
		{Filter{Repo: "histori"}, "a"},               // base name
		{Filter{Repo: "/home/u/code/histori"}, "a"},  // full path
		{Filter{Repo: "/home/u/code/histori/"}, "a"}, // trailing slash
		{Filter{Repo: "other-histori"}, "b"},         // not a suffix match on "histori"
		{Filter{Repo: "hist%ri"}, "c"},               // % is literal
		{Filter{Repo: "hist_ri"}, "d"},               // _ is literal
		{Filter{Branch: "main"}, "a,d"},
		{Filter{Branch: "feat/x"}, "b"},
		{Filter{Branch: "mai"}, ""},
		{Filter{Cwd: "/a/b"}, "b,d"}, // itself and below, not /a/bc
		{Filter{Cwd: "/a/b/"}, "b,d"},
		{Filter{Cwd: "/home/u/code"}, "a"},
		{Filter{Cwd: "/"}, "a,b,c,d"},
		{Filter{Repo: "nota"}, "e,f"},                  // repo ID name, whatever the path
		{Filter{Repo: "Banjo/Nota"}, "e,f"},            // owner/name, any case
		{Filter{Repo: "github.com/banjo/nota"}, "e,f"}, // whole ID
		{Filter{Repo: "anjo/nota"}, ""},                // not a suffix match on a segment
		{Filter{Repo: "nota-old"}, "e"},                // the path still matches
		{Filter{Model: "opus-5.5"}, "e,f"},             // "." and "-" are the same
		{Filter{Model: "claude_opus"}, "a,e,f"},
		{Filter{Model: "OPUS"}, "a,e,f"}, // case-insensitive substring
		{Filter{Model: "gpt"}, "c"},
		{Filter{Model: "flash", Branch: "feat/x"}, "b"},
		{Filter{Model: "flash", Branch: "main"}, ""},
	} {
		if got := names(c.f); got != c.want {
			t.Errorf("%+v: %q, want %q", c.f, got, c.want)
		}
	}
	st, err := x.Stats(ctx, &Filter{Branch: "main"}, 0)
	if err != nil || st.Sessions != 2 {
		t.Errorf("stats --branch: %d %v", st.Sessions, err)
	}
}
