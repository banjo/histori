package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/protocol"
	"github.com/banjo/histori/internal/record"
	"github.com/banjo/histori/internal/syncclient"
)

// serverRecords counts the records the server holds.
func serverRecords(t *testing.T, s *testServer) int {
	t.Helper()
	var n int
	if err := s.srv.Store().DB().QueryRow(`SELECT count(*) FROM records`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSwitchToPullOnly: a machine that pushed its sessions switches to
// push = false. The next command withholds them and says so once; new
// messages are not pushed; the server and the other machine keep the
// earlier copy.
func TestSwitchToPullOnly(t *testing.T) {
	s := newTestServer(t)
	a, b := newMachine(t, "hermesbox"), newMachine(t, "laptop")
	hdb := a.withHermes()
	pair(t, s, a, b)
	if out := a.must("sync"); strings.Contains(out, "pushed 0,") {
		t.Fatalf("a first sync: %s", out)
	}
	b.must("sync")
	before := serverRecords(t, s)

	a.must("config", "set", "sync.push", "false")
	const native = "20261218_100000_disc0001"
	if err := hermestest.AddMessage(hdb, native, "pull-only-1", "user", "kept on the work machine: quokkas", 1797589000); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := a.run("", "sync")
	if code != 0 || !strings.Contains(errOut, "stopped syncing") || !strings.Contains(errOut, "were already on the server") ||
		!strings.Contains(out, "sync: pushed 0,") {
		t.Fatalf("a sync after switch: %d\n%s%s", code, out, errOut)
	}
	if n := serverRecords(t, s); n != before {
		t.Fatalf("server records %d -> %d", before, n)
	}
	if out, errOut, _ := a.run("", "sync"); strings.Contains(errOut, "stopped syncing") || !strings.Contains(out, "pushed 0,") {
		t.Fatalf("second sync: %s%s", out, errOut)
	}
	b.must("sync")
	if out := b.must("show", native); !strings.Contains(out, "Installera atuin") || strings.Contains(out, "quokkas") {
		t.Fatalf("b show: %s", out)
	}
	if out := a.must("search", "quokkas"); !strings.Contains(out, "Installera atuin") {
		t.Fatalf("a search own new message: %s", out)
	}
}

// appendConfig adds TOML to the machine's config file.
func (m *machine) appendConfig(toml string) {
	m.t.Helper()
	p := filepath.Join(m.home, ".config", "histori", "config.toml")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		m.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("\n" + toml + "\n"); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) dataDir() string { return filepath.Join(m.home, ".local", "share", "histori") }

// hostID is the machine's host ID.
func (m *machine) hostID() string {
	m.t.Helper()
	h, err := config.LoadHost(m.dataDir(), "")
	if err != nil {
		m.t.Fatal(err)
	}
	return h.ID
}

// keys loads the machine's account subkeys and device token for s.
func (m *machine) keys(s *testServer) (crypto.Keys, string) {
	m.t.Helper()
	for k, v := range m.env {
		m.t.Setenv(k, v)
	}
	ak, err := syncclient.LoadKey(s.ts.URL)
	if err != nil {
		m.t.Fatal(err)
	}
	amk, err := crypto.AMKFromBytes(ak.Key)
	if err != nil {
		m.t.Fatal(err)
	}
	tok, err := syncclient.LoadToken(s.ts.URL)
	if err != nil {
		m.t.Fatal(err)
	}
	return crypto.Subkeys(amk, ak.Version), tok
}

// indexed is a session as the machine's index holds it.
type indexed struct {
	UID, Native, Title, Hash string
	Withheld, Pushed         int
}

// sessions reads the machine's index directly: the sessions of hostID.
func (m *machine) sessions(hostID string) []indexed {
	m.t.Helper()
	x, err := index.OpenReadOnly(context.Background(), filepath.Join(m.dataDir(), "index.db"))
	if err != nil {
		m.t.Fatal(err)
	}
	defer x.Close()
	rows, err := x.DB().Query(`SELECT uid, native_id, title, content_hash, withheld, pushed FROM sessions WHERE host_id = ? ORDER BY uid`, hostID)
	if err != nil {
		m.t.Fatal(err)
	}
	defer rows.Close()
	var out []indexed
	for rows.Next() {
		var s indexed
		if err := rows.Scan(&s.UID, &s.Native, &s.Title, &s.Hash, &s.Withheld, &s.Pushed); err != nil {
			m.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// secrets collects what must never reach the server about a set of
// sessions: plaintext identifiers and the opaque group and record IDs
// their records would carry.
type secrets struct {
	keys crypto.Keys
	m    map[string]string // marker -> label
}

func newSecrets(keys crypto.Keys, plain ...string) *secrets {
	s := &secrets{keys: keys, m: map[string]string{}}
	for _, p := range plain {
		s.m[p] = "plaintext " + p
	}
	return s
}

// add records a session's identifiers at its current content hash.
func (s *secrets) add(x indexed) {
	s.m[x.UID] = "session UID " + x.UID
	s.m[x.Native] = "native ID of " + x.UID
	s.m[record.Group(s.keys.Grp, x.UID)] = "group of " + x.UID
	for _, id := range []string{
		record.ID(s.keys.ID, record.KindReplace, x.UID, x.Hash, 1, 1),
		record.ID(s.keys.ID, record.KindAppend, x.UID, x.Hash, 0, 0),
		record.ID(s.keys.ID, record.KindMeta, x.UID, x.Hash, 0, 0),
		record.ID(s.keys.ID, record.KindForget, x.UID, "", 0, 0),
	} {
		s.m[id] = "record ID of " + x.UID
	}
}

// assertNotSent fails if any recorded request carries a secret in its URI
// or body.
func (s *secrets) assertNotSent(t *testing.T, reqs []recorded) {
	t.Helper()
	if len(reqs) == 0 {
		t.Fatal("no requests recorded")
	}
	for _, r := range reqs {
		for marker, label := range s.m {
			if marker == "" {
				continue
			}
			if bytes.Contains(r.Body, []byte(marker)) || strings.Contains(r.URI, marker) {
				t.Fatalf("%s %s carries %s", r.Method, r.URI, label)
			}
		}
	}
}

// pushes returns the records POSTed with token.
func pushes(t *testing.T, reqs []recorded, token string) (posts int, recs []protocol.Record) {
	t.Helper()
	for _, r := range reqs {
		if r.Method != "POST" || !strings.HasPrefix(r.URI, "/v1/records") || r.Auth != "Bearer "+token {
			continue
		}
		posts++
		var pr protocol.PushRequest
		if err := json.Unmarshal(r.Body, &pr); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, pr.Records...)
	}
	return posts, recs
}

// open decrypts a pushed record.
func openRecord(t *testing.T, keys crypto.Keys, r protocol.Record) record.Payload {
	t.Helper()
	b, err := crypto.Open(keys.Enc, r.Nonce, r.Ciphertext, crypto.RecordAAD(r.ID, r.HostID, r.KeyVersion))
	if err != nil {
		t.Fatal(err)
	}
	p, err := record.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// startWatch runs `histori watch` as its own process on m.
func (m *machine) startWatch() (*exec.Cmd, *syncBuffer) {
	m.t.Helper()
	cmd := exec.Command(os.Args[0], "watch", "--poll", "1h", "--debounce", "50ms")
	cmd.Env = append(os.Environ(), "HISTORI_TEST_RUN_MAIN=1")
	for k, v := range m.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	waitFor(m.t, out, "watching")
	return cmd, out
}

func stopWatch(t *testing.T, cmd *exec.Cmd, out *syncBuffer) {
	t.Helper()
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("watch exit: %v\n%s", err, out.String())
	}
}

// mcpSearch calls the MCP threads_search tool on m.
func (m *machine) mcpSearch(query string) string {
	m.t.Helper()
	for k, v := range m.env {
		m.t.Setenv(k, v)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan int, 1)
	go func() { done <- run([]string{"mcp"}, inR, outW, io.Discard); outW.Close() }()
	lines := bufio.NewScanner(outR)
	lines.Buffer(make([]byte, 1<<20), 4<<20)
	send := func(req string, reply bool) string {
		if _, err := io.WriteString(inW, req+"\n"); err != nil {
			m.t.Fatal(err)
		}
		if !reply {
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
			m.t.Fatal("mcp: no response")
			return ""
		}
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, true)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, false)
	q, _ := json.Marshal(query)
	res := send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"threads_search","arguments":{"query":`+string(q)+`}}}`, true)
	inW.Close()
	<-done
	return res
}

const workCanary = "CANARY-work-only-e41b07"

// TestPullOnlyNeverUploads: a pull-only machine ingests, syncs, watches,
// edits tags, rebuilds, re-keys and forgets its own sessions, and the
// server never receives a byte about them: no POST at all, and no
// request carrying a title, the canary, a native ID, a session UID, a
// group or a record ID of its sessions. It still receives everything,
// and edits of pulled sessions go out without own data.
func TestPullOnlyNeverUploads(t *testing.T) {
	s := newTestServer(t)
	mac, work := newMachine(t, "mac"), newMachine(t, "work")
	mdb := mac.withHermes()
	wdb := work.withHermes()
	if err := hermestest.AddMessage(mdb, "20261218_100000_disc0001", "mac-1", "user", "only on the mac: wombats", 1797588300); err != nil {
		t.Fatal(err)
	}
	if err := hermestest.AddMessage(wdb, "20261218_100000_disc0001", "work-1", "user", "remember "+workCanary, 1797588300); err != nil {
		t.Fatal(err)
	}
	work.appendConfig("[host]\ntags = [\"jobb\"]\n[sync]\npush = false")
	// Ingested before pairing, so `setup --code` re-keys (ReemitOwn) them.
	work.must("ingest")
	pair(t, s, mac, work)
	keys, workToken := work.keys(s)
	workHost := work.hostID()
	sec := newSecrets(keys, workCanary, workHost)
	collect := func() {
		t.Helper()
		own := work.sessions(workHost)
		if len(own) == 0 {
			t.Fatal("work has no own sessions")
		}
		for _, x := range own {
			if x.Withheld != 1 || x.Pushed != 0 {
				t.Fatalf("own session %s: withheld %d pushed %d", x.UID, x.Withheld, x.Pushed)
			}
			sec.add(x)
		}
	}
	collect()

	mac.must("sync")
	if out := work.must("sync"); !strings.Contains(out, "sync: pushed 0,") || strings.Contains(out, "(0 applied)") {
		t.Fatalf("work sync: %s", out)
	}
	own := work.sessions(workHost)
	work.must("tag", "add", own[0].UID, "extra")
	collect()
	work.must("host", "tag", "add", "x", "--apply-existing")
	collect()
	work.must("ingest", "--rebuild")
	collect()

	// One watch cycle: an own change, then an SSE nudge from the mac.
	cmd, wout := work.startWatch()
	if err := hermestest.AddMessage(wdb, "20261218_100500_tele0001", "work-2", "user", "watched "+workCanary, 1797588600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, wout, "sessions changed")
	if err := hermestest.AddMessage(mdb, "20261218_100500_tele0001", "mac-2", "user", "pelicans from the mac", 1797588600); err != nil {
		t.Fatal(err)
	}
	if out := mac.must("sync"); !strings.Contains(out, "pushed 1,") {
		t.Fatalf("mac sync: %s", out)
	}
	waitFor(t, wout, "pulled 1 (1 applied)")
	stopWatch(t, cmd, wout)
	collect()

	work.must("forget", own[len(own)-1].UID, "-y")
	work.must("sync")

	reqs := s.requests()
	if posts, recs := pushes(t, reqs, workToken); posts != 0 || len(recs) != 0 {
		t.Fatalf("work POSTed %d times (%d records)", posts, len(recs))
	}
	sec.assertNotSent(t, reqs)
	assertNoPlaintext(t, s, mac, workCanary)

	// AC3: everything from the mac arrived and is searchable, also over MCP.
	if out := work.must("search", "wombats"); !strings.Contains(out, "Installera atuin") {
		t.Fatalf("work search mac term: %s", out)
	}
	if out := work.must("list", "--host", "mac"); out == "" {
		t.Fatal("work list --host mac is empty")
	}
	if res := work.mcpSearch("pelicans"); !strings.Contains(res, "20261218_100500_tele0001") {
		t.Fatalf("mcp threads_search: %s", res)
	}

	// AC6: edits of pulled sessions go out, and only they do.
	macSessions := work.sessions(mac.hostID())
	if len(macSessions) < 2 {
		t.Fatalf("mac sessions on work: %d", len(macSessions))
	}
	mark := len(reqs)
	work.must("tag", "add", macSessions[0].UID, "fromwork")
	work.must("forget", macSessions[1].UID, "-y")
	reqs = s.requests()
	_, recs := pushes(t, reqs[mark:], workToken)
	if len(recs) != 2 {
		t.Fatalf("work pushed %d records for 2 edits of pulled sessions", len(recs))
	}
	macUIDs := map[string]bool{}
	for _, x := range macSessions {
		macUIDs[x.UID] = true
	}
	for _, r := range recs {
		p := openRecord(t, keys, r)
		if !macUIDs[p.SessionUID] || (p.Session != nil && p.Session.HostID == workHost) {
			t.Fatalf("pushed a record for %s", p.SessionUID)
		}
	}
	// Records carry the pushing host's ID: from here on work's host ID is
	// on the server (it pushed), its sessions still are not.
	delete(sec.m, workHost)
	sec.assertNotSent(t, reqs)
	if out := mac.must("sync"); !strings.Contains(out, "applied") {
		t.Fatalf("mac sync: %s", out)
	}
	if out := mac.must("list", "--json", "--tag", "fromwork"); !strings.Contains(out, macSessions[0].UID) {
		t.Fatalf("mac did not get the tag: %s", out)
	}
}

// TestPullOnlyStatus: `sync push off` withholds the machine's sessions
// at once; sync status, list markers, --local-only and the JSON sync
// field show them. Turning push back on releases nothing.
func TestPullOnlyStatus(t *testing.T) {
	work := newMachine(t, "work")
	work.withHermes()
	work.must("ingest")
	if out := work.must("list"); strings.Contains(out, "[local-only]") {
		t.Fatalf("default list has a marker: %s", out)
	}
	out, errOut, code := work.run("", "sync", "push", "off")
	if code != 0 || !strings.Contains(out, "sync.push = false") || !strings.Contains(errOut, "stopped syncing (none of them was on the server)") {
		t.Fatalf("sync push off: %d\n%s%s", code, out, errOut)
	}
	if out := work.must("sync", "push"); out != "push: off (pull-only)\n" {
		t.Fatalf("sync push: %q", out)
	}
	if out := work.must("config", "show"); !strings.Contains(out, "[sync]\npush = false\n") {
		t.Fatalf("config show: %s", out)
	}
	all := work.must("list", "--json", "--limit", "100")
	var sessions, local []struct {
		UID  string `json:"uid"`
		Sync string `json:"sync"`
	}
	if err := json.Unmarshal([]byte(all), &sessions); err != nil || len(sessions) == 0 {
		t.Fatalf("list --json: %v %s", err, all)
	}
	if err := json.Unmarshal([]byte(work.must("list", "--local-only", "--json", "--limit", "100")), &local); err != nil {
		t.Fatal(err)
	}
	if len(local) != len(sessions) {
		t.Fatalf("--local-only: %d of %d sessions", len(local), len(sessions))
	}
	for _, s := range local {
		if s.Sync != "local-only" {
			t.Fatalf("%s: sync %q", s.UID, s.Sync)
		}
	}
	if out := work.must("list"); !strings.Contains(out, "[local-only]") {
		t.Fatalf("list marker: %s", out)
	}
	if out := work.must("search", "atuin", "--local-only"); !strings.Contains(out, "Installera atuin") {
		t.Fatalf("search --local-only: %s", out)
	}
	want := "withheld:  " + strconv.Itoa(len(sessions)) + " local-only, 0 stopped\n"
	st := work.must("sync", "status")
	if !strings.Contains(st, "push:      off (pull-only)") || !strings.Contains(st, want) {
		t.Fatalf("sync status: %s", st)
	}
	if js := work.must("sync", "status", "--json"); !strings.Contains(js, `"mode": "off"`) || !strings.Contains(js, `"local_only": `+strconv.Itoa(len(sessions))) {
		t.Fatalf("sync status --json: %s", js)
	}

	// On again: new sessions would sync, the withheld ones stay local.
	work.must("sync", "push", "on")
	st = work.must("sync", "status")
	if !strings.Contains(st, "push:      all") || !strings.Contains(st, want) {
		t.Fatalf("sync status after on: %s", st)
	}
	if _, errOut, code := work.run("", "sync", "push", "maybe"); code == 0 || !strings.Contains(errOut, "want on or off") {
		t.Fatalf("sync push maybe: %d %s", code, errOut)
	}
}

// TestBackfillCLI: a session a tag rule withholds stays local after the
// tag is removed (sticky) until `sync backfill`, which asks, then pushes
// it in full.
func TestBackfillCLI(t *testing.T) {
	s := newTestServer(t)
	mac, work := newMachine(t, "mac"), newMachine(t, "work")
	work.withHermes()
	work.appendConfig("[[sync.rules]]\npush = false\ntags = [\"jobb\"]")
	work.must("ingest")
	var shown struct {
		Session struct {
			UID          string `json:"uid"`
			MessageCount int    `json:"message_count"`
		} `json:"session"`
	}
	if err := json.Unmarshal([]byte(work.must("show", "20261218_100000_disc0001", "--json")), &shown); err != nil {
		t.Fatal(err)
	}
	uid := shown.Session.UID
	work.must("tag", "add", uid, "jobb")
	pair(t, s, mac, work)
	work.must("sync")
	mac.must("sync")
	if _, _, code := mac.run("", "show", uid); code == 0 {
		t.Fatal("mac has the jobb session")
	}

	work.must("tag", "rm", uid, "jobb")
	// The session's children (continuations, subagents) were withheld with
	// it, and are released with it.
	var local []struct {
		UID  string `json:"uid"`
		Sync string `json:"sync"`
	}
	if err := json.Unmarshal([]byte(work.must("list", "--json", "--local-only", "--all")), &local); err != nil {
		t.Fatal(err)
	}
	n := strconv.Itoa(len(local))
	if len(local) < 2 || !strings.Contains(fmt.Sprint(local), uid+" local-only") {
		t.Fatalf("after tag rm: %+v", local)
	}
	if _, errOut, _ := work.run("", "sync"); !strings.Contains(errOut, n+" withheld sessions are now allowed by your rules: run `histori sync backfill`") {
		t.Fatalf("sync hint: %s", errOut)
	}
	if st := work.must("sync", "status"); !strings.Contains(st, "push:      by rules (1)") || !strings.Contains(st, n+" withheld sessions are now allowed") {
		t.Fatalf("sync status: %s", st)
	}
	before := serverRecords(t, s)
	if out := work.must("sync", "backfill", "--dry-run"); !strings.Contains(out, n+" withheld sessions are allowed") ||
		!strings.Contains(out, "by harness: hermes "+n) || !strings.Contains(out, "dry run") {
		t.Fatalf("dry run: %s", out)
	}
	if _, errOut, code := work.run("", "sync", "backfill"); code == 0 || !strings.Contains(errOut, "--yes") {
		t.Fatalf("backfill without --yes: %d %s", code, errOut)
	}
	if n := serverRecords(t, s); n != before {
		t.Fatalf("server records %d -> %d before --yes", before, n)
	}
	if out := work.must("sync", "backfill", "--yes"); !strings.Contains(out, "released "+n+" sessions") || !strings.Contains(out, "pushed "+n+" records") {
		t.Fatalf("backfill: %s", out)
	}
	if out := work.must("list", "--json", "--local-only", "--all"); out != "[]\n" {
		t.Fatalf("still local after backfill: %s", out)
	}
	if out := work.must("sync", "backfill", "--dry-run"); !strings.Contains(out, "nothing to upload") {
		t.Fatalf("second backfill: %s", out)
	}
	mac.must("sync")
	var got struct {
		Session struct {
			MessageCount int `json:"message_count"`
		} `json:"session"`
	}
	if err := json.Unmarshal([]byte(mac.must("show", uid, "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if got.Session.MessageCount != shown.Session.MessageCount || got.Session.MessageCount == 0 {
		t.Fatalf("mac has %d messages, work %d", got.Session.MessageCount, shown.Session.MessageCount)
	}
}

// TestUnpushCLI: a machine that pushed switches to pull-only and unpushes
// its stopped sessions: the other machine forgets them, this one keeps
// them as unpushed, and they never sync again.
func TestUnpushCLI(t *testing.T) {
	s := newTestServer(t)
	mac, work := newMachine(t, "mac"), newMachine(t, "work")
	mac.withHermes()
	wdb := work.withHermes()
	pair(t, s, mac, work)
	mac.must("sync")
	work.must("sync")
	mac.must("sync")
	workHost := work.hostID()
	own := work.sessions(workHost)
	if len(own) == 0 {
		t.Fatal("no own sessions")
	}
	uid := own[0].UID
	if _, _, code := mac.run("", "show", uid); code != 0 {
		t.Fatal("mac does not have work's session")
	}
	macUID := work.sessions(mac.hostID())[0].UID
	if _, errOut, code := work.run("", "sync", "unpush", macUID, "--yes"); code == 0 || !strings.Contains(errOut, "from another machine") {
		t.Fatalf("unpush a mac session: %d %s", code, errOut)
	}

	_, errOut, _ := work.run("", "sync", "push", "off")
	if !strings.Contains(errOut, "`histori sync unpush --stopped` removes them") {
		t.Fatalf("push off: %s", errOut)
	}
	if _, errOut, code := work.run("", "sync", "unpush", "--stopped"); code == 0 || !strings.Contains(errOut, "--yes") {
		t.Fatalf("unpush without --yes: %d %s", code, errOut)
	}
	out := work.must("sync", "unpush", "--stopped", "--yes")
	n := strconv.Itoa(len(own))
	if !strings.Contains(out, "unpushed "+n+" sessions") || !strings.Contains(out, "pushed "+n+" tombstones") {
		t.Fatalf("unpush --stopped: %s", out)
	}
	mac.must("sync")
	if _, _, code := mac.run("", "show", uid); code == 0 {
		t.Fatal("mac still has the unpushed session")
	}
	if out := work.must("show", uid, "--json"); !strings.Contains(out, `"sync": "unpushed"`) {
		t.Fatalf("work show: %s", out)
	}
	if out := work.must("list"); !strings.Contains(out, "[unpushed]") {
		t.Fatalf("work list: %s", out)
	}
	if st := work.must("sync", "status"); !strings.Contains(st, "0 stopped, "+n+" unpushed") {
		t.Fatalf("sync status: %s", st)
	}

	// Allowed again, edited, backfilled: still never queued or pushed.
	work.must("sync", "push", "on")
	if err := hermestest.AddMessage(wdb, own[0].Native, "after-unpush", "user", "after the unpush: narwhals", 1797589999); err != nil {
		t.Fatal(err)
	}
	if out := work.must("sync", "backfill", "--yes"); !strings.Contains(out, "nothing to upload") {
		t.Fatalf("backfill: %s", out)
	}
	before := serverRecords(t, s)
	work.must("sync")
	for _, x := range work.sessions(workHost) {
		if x.Withheld != 2 {
			t.Fatalf("%s: withheld %d", x.UID, x.Withheld)
		}
	}
	x, err := index.OpenReadOnly(context.Background(), filepath.Join(work.dataDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := x.OutboxIDs(context.Background())
	x.Close()
	if err != nil || len(ids) != 0 {
		t.Fatalf("work outbox: %v %v", ids, err)
	}
	if n := serverRecords(t, s); n != before {
		t.Fatalf("server records %d -> %d", before, n)
	}
	mac.must("sync")
	if out := mac.must("search", "narwhals"); strings.Contains(out, own[0].Native) {
		t.Fatalf("mac got the later message: %s", out)
	}
	if _, errOut, code := work.run("", "sync", "unpush", uid, "--yes"); code == 0 || !strings.Contains(errOut, "already removed") {
		t.Fatalf("unpush twice: %d %s", code, errOut)
	}
}

// TestTagEditWithholds: tagging a session with a tag a rule withholds
// says so, and a withheld session's tag line is marked local-only.
func TestTagEditWithholds(t *testing.T) {
	work := newMachine(t, "work")
	work.withHermes()
	work.appendConfig("[[sync.rules]]\npush = false\ntags = [\"jobb\"]")
	work.must("ingest")
	const native = "20261218_101500_cli00001"
	out, errOut, code := work.run("", "tag", "add", native, "jobb")
	if code != 0 || !strings.Contains(out, "jobb (local only: not synced)") ||
		!strings.Contains(errOut, "1 sessions now kept on this machine by your push rules") {
		t.Fatalf("tag add jobb: %d\n%s%s", code, out, errOut)
	}
	if out := work.must("tag", "add", native, "more"); !strings.Contains(out, "(local only: not synced)") {
		t.Fatalf("tag add on a withheld session: %s", out)
	}
	out, errOut, code = work.run("", "host", "tag", "add", "jobb", "--apply-existing")
	if code != 0 || !strings.Contains(errOut, "sessions now kept on this machine by your push rules") {
		t.Fatalf("host tag add jobb: %d\n%s%s", code, out, errOut)
	}
	var all []struct {
		UID  string `json:"uid"`
		Sync string `json:"sync"`
	}
	if err := json.Unmarshal([]byte(work.must("list", "--json", "--all", "--limit", "100")), &all); err != nil || len(all) == 0 {
		t.Fatal(err)
	}
	for _, x := range all {
		if x.Sync != "local-only" {
			t.Fatalf("host tag jobb left %s syncing (%q)", x.UID, x.Sync)
		}
	}
}

// TestRulesNeverUpload: a machine that pushes, with a tag rule and a
// paths rule, uploads only its other sessions: nothing about the
// withheld ones reaches the server, and every pushed record decrypts to
// an allowed session. A tag pulled from another machine stops a session.
func TestRulesNeverUpload(t *testing.T) {
	s := newTestServer(t)
	mac, work := newMachine(t, "mac"), newMachine(t, "work")
	mac.withHermes()
	wdb := work.withHermes()
	workDir := filepath.Join(work.home, "work")
	const tagged, pathed, free = "20261218_100500_tele0001", "20261218_101000_slac0001", "20261218_101500_cli00001"
	if _, err := wdb.Exec(`UPDATE sessions SET cwd = ? WHERE id = ?`, filepath.Join(workDir, "acme", "repo"), pathed); err != nil {
		t.Fatal(err)
	}
	for i, native := range []string{tagged, pathed} {
		if err := hermestest.AddMessage(wdb, native, "secret-"+strconv.Itoa(i), "user", "rule says no: "+workCanary, 1797588400+float64(i)); err != nil {
			t.Fatal(err)
		}
	}
	work.appendConfig("[[sync.rules]]\npush = false\ntags = [\"jobb\"]\n[[sync.rules]]\npush = false\npaths = [\"" + workDir + "\"]")
	work.must("ingest")
	work.must("tag", "add", tagged, "jobb")
	pair(t, s, mac, work)
	keys, workToken := work.keys(s)
	workHost := work.hostID()

	mac.must("sync")
	if out := work.must("sync"); strings.Contains(out, "sync: pushed 0,") {
		t.Fatalf("work pushed nothing: %s", out)
	}
	own := work.sessions(workHost)
	sec := newSecrets(keys, workCanary)
	allowed := map[string]bool{}
	var withheld []string
	for _, x := range own {
		if x.Withheld != 0 {
			sec.add(x)
			withheld = append(withheld, x.Native)
			continue
		}
		allowed[x.UID] = true
	}
	// The tagged session, its fork, and the session under the path.
	for _, n := range []string{tagged, "20261218_103500_fork0001", pathed} {
		if !slices.Contains(withheld, n) {
			t.Fatalf("%s not withheld (withheld: %v)", n, withheld)
		}
	}
	if !allowed[model.SessionUID(model.HarnessHermes, workHost, "default", free)] {
		t.Fatalf("free session not allowed: %+v", own)
	}
	for _, x := range work.sessions(mac.hostID()) {
		allowed[x.UID] = true
	}
	// A new message in a withheld session and in a free one.
	if err := hermestest.AddMessage(wdb, pathed, "secret-late", "user", "later: "+workCanary, 1797588500); err != nil {
		t.Fatal(err)
	}
	if err := hermestest.AddMessage(wdb, free, "free-late", "user", "this one may go", 1797589005); err != nil {
		t.Fatal(err)
	}
	if out := work.must("sync"); !strings.Contains(out, "pushed 1,") {
		t.Fatalf("work second sync: %s", out)
	}
	work.must("ingest", "--rebuild")
	work.must("sync")

	reqs := s.requests()
	posts, recs := pushes(t, reqs, workToken)
	if posts == 0 || len(recs) == 0 {
		t.Fatal("work pushed nothing")
	}
	for _, r := range recs {
		if p := openRecord(t, keys, r); !allowed[p.SessionUID] {
			t.Fatalf("pushed a record of %s", p.SessionUID)
		}
	}
	delete(sec.m, workHost)
	sec.assertNotSent(t, reqs)
	assertNoPlaintext(t, s, mac, workCanary)

	// The mac tags work's free session jobb: on work it becomes stopped
	// and its next change is not pushed.
	freeUID := model.SessionUID(model.HarnessHermes, workHost, "default", free)
	mac.must("sync")
	mac.must("tag", "add", freeUID, "jobb")
	work.must("sync")
	if out := work.must("show", freeUID, "--json"); !strings.Contains(out, `"sync": "stopped"`) || !strings.Contains(out, `"jobb"`) {
		t.Fatalf("free session after the pulled tag: %s", out)
	}
	mark := len(s.requests())
	if err := hermestest.AddMessage(wdb, free, "free-later", "user", "after the jobb tag: "+workCanary, 1797589010); err != nil {
		t.Fatal(err)
	}
	if out := work.must("sync"); !strings.Contains(out, "pushed 0,") {
		t.Fatalf("stopped session pushed: %s", out)
	}
	_, recs = pushes(t, s.requests()[mark:], workToken)
	if len(recs) != 0 {
		t.Fatalf("%d records pushed after the session stopped", len(recs))
	}
	assertNoPlaintext(t, s, mac, workCanary)
}
