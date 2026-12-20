package main

import (
	"strings"
	"testing"
)

// TestIngestRefreshMeta: --refresh-meta picks up a metadata-only change
// the source's revision does not show, reports it, hints at missing host
// tags without changing tags, and excludes --rebuild.
func TestIngestRefreshMeta(t *testing.T) {
	m := newMachine(t, "mini")
	db := m.withHermes()
	if out := m.must("ingest"); !strings.Contains(out, "sessions changed") || strings.Contains(out, "metadata refreshed") {
		t.Fatalf("first ingest: %s", out)
	}
	// Hermes' revision does not cover the branch: a plain ingest misses it.
	if _, err := db.Exec(`UPDATE sessions SET git_branch = 'release/next' WHERE id = '20261218_100500_tele0001'`); err != nil {
		t.Fatal(err)
	}
	if out := m.must("ingest"); !strings.HasPrefix(out, "0 sessions changed, 0 messages\n") {
		t.Fatalf("plain ingest: %s", out)
	}
	m.appendConfig("[host]\ntags = [\"home\"]")
	out, errOut, code := m.run("", "ingest", "--refresh-meta")
	if code != 0 || !strings.Contains(out, "0 sessions changed, 0 messages, 1 metadata refreshed\n") {
		t.Fatalf("refresh: exit %d\n%s%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "host tag add home --apply-existing") || !strings.Contains(errOut, "sessions from this machine lack") {
		t.Errorf("no host tag hint: %s", errOut)
	}
	if show := m.must("show", "20261218_100500_tele0001"); !strings.Contains(show, "(release/next)") {
		t.Errorf("branch not refreshed:\n%s", show)
	}
	for _, s := range m.list() {
		if len(s.Tags) > 0 {
			t.Fatalf("refresh changed tags: %+v", s)
		}
	}
	// The metadata filters find it.
	for _, args := range [][]string{{"--branch", "release/next"}, {"--repo", "budget"}, {"--repo", "/srv/budget"},
		{"--model", "OPUS", "--platform", "telegram"}} {
		if got := m.list(args...); len(got) != 1 || !strings.HasSuffix(got[0].UID, "tele0001") {
			t.Errorf("list %v: %+v", args, got)
		}
	}
	if got := m.list("--cwd", "/home/banjo/code"); len(got) != 1 || !strings.HasSuffix(got[0].UID, "cli00001") {
		t.Errorf("list --cwd: %+v", got)
	}
	if out := m.must("ingest", "--refresh-meta"); !strings.Contains(out, ", 0 metadata refreshed\n") {
		t.Errorf("second refresh: %s", out)
	}
	out, errOut, code = m.run("", "ingest", "--refresh-meta", "--rebuild")
	if code != 1 || out != "" || !strings.Contains(errOut, "refresh-meta") {
		t.Errorf("--refresh-meta --rebuild: exit %d\n%s%s", code, out, errOut)
	}
}

// TestMetaRefreshSyncs: a metadata refresh pushes only session.meta
// records, one per changed session, and the other machine shows the new
// metadata.
func TestMetaRefreshSyncs(t *testing.T) {
	s := newTestServer(t)
	a, b := newMachine(t, "hermesbox"), newMachine(t, "laptop")
	db := a.withHermes()
	a.must("ingest")
	pair(t, s, a, b)
	a.must("sync")
	b.must("sync")
	if _, err := db.Exec(`UPDATE sessions SET git_branch = 'release/next', input_tokens = 99999
		WHERE id IN ('20261218_100500_tele0001', '20261218_100000_disc0001')`); err != nil {
		t.Fatal(err)
	}
	if out := a.must("ingest", "--refresh-meta"); !strings.Contains(out, "0 messages, 2 metadata refreshed") {
		t.Fatalf("refresh: %s", out)
	}
	if k := a.outboxKinds(); len(k) != 1 || k["session.meta"] != 2 {
		t.Fatalf("outbox after refresh: %v", k)
	}
	if out := a.must("sync", "--no-ingest"); !strings.Contains(out, "pushed 2,") {
		t.Fatalf("a sync: %s", out)
	}
	b.must("sync", "--no-ingest")
	if out := b.must("show", "20261218_100500_tele0001"); !strings.Contains(out, "(release/next)") || !strings.Contains(out, "99999 in") {
		t.Errorf("b show:\n%s", out)
	}
	if out := b.must("list", "--origin", "remote"); !strings.Contains(out, "hermesbox") || strings.Contains(out, "(here)") {
		t.Errorf("b list remote:\n%s", out)
	}
}
