package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/protocol"
)

func hexID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// rec builds a sealed-looking record (random bytes stand in for
// ciphertext; the server never opens it).
func rec(host string, hostSeq int64, group, op string, size int) protocol.Record {
	ct := make([]byte, size)
	_, _ = rand.Read(ct)
	nonce := make([]byte, 24)
	_, _ = rand.Read(nonce)
	return protocol.Record{ID: hexID(), HostID: host, HostSeq: hostSeq, Group: group, KeyVersion: 1, Op: op, Nonce: nonce, Ciphertext: ct}
}

// keyed creates a user with key version 1 set up.
func (e *env) keyed(email string) string {
	e.t.Helper()
	tok := e.user(email)
	if st, perr := e.json(tok, "PUT", "/v1/keys", protocol.PutKeyRequest{KeyCheck: protocol.KeyCheck{Version: 1,
		Nonce: make([]byte, 24), Check: []byte("sealed")}}, nil); st != 204 {
		e.t.Fatalf("put key: %d %+v", st, perr)
	}
	return tok
}

func (e *env) push(tok string, recs ...protocol.Record) (int, protocol.PushResponse, protocol.Error) {
	e.t.Helper()
	var out protocol.PushResponse
	st, perr := e.json(tok, "POST", "/v1/records", protocol.PushRequest{Records: recs}, &out)
	return st, out, perr
}

func (e *env) pull(tok string, since int64, limit int) protocol.PullResponse {
	e.t.Helper()
	var out protocol.PullResponse
	if st, perr := e.json(tok, "GET", fmt.Sprintf("/v1/records?since=%d&limit=%d", since, limit), nil, &out); st != 200 {
		e.t.Fatalf("pull: %d %+v", st, perr)
	}
	return out
}

func TestPushPullCursor(t *testing.T) {
	e := newEnv(t, Config{})
	tok := e.keyed("a@example.com")
	g1, g2 := hexID(), hexID()
	r1, r2, r3 := rec("h1", 1, g1, "replace", 100), rec("h1", 2, g1, "append", 50), rec("h2", 1, g2, "replace", 10)
	st, res, perr := e.push(tok, r1, r2, r3)
	if st != 200 || res.Accepted != 3 || res.Duplicates != 0 || res.Cursor != 3 {
		t.Fatalf("push: %d %+v %+v", st, res, perr)
	}
	// Pushing again is idempotent.
	if _, res, _ := e.push(tok, r1, r2); res.Accepted != 0 || res.Duplicates != 2 || res.Cursor != 3 {
		t.Fatalf("re-push: %+v", res)
	}
	page := e.pull(tok, 0, 2)
	if len(page.Records) != 2 || !page.More || page.Cursor != 2 || page.Records[0].ID != r1.ID || page.Records[0].Seq != 1 ||
		!bytes.Equal(page.Records[0].Ciphertext, r1.Ciphertext) || page.Records[1].HostSeq != 2 {
		t.Fatalf("page 1: %+v", page)
	}
	page = e.pull(tok, page.Cursor, 2)
	if len(page.Records) != 1 || page.More || page.Cursor != 3 || page.Records[0].ID != r3.ID {
		t.Fatalf("page 2: %+v", page)
	}
	if page := e.pull(tok, 3, 10); len(page.Records) != 0 || page.Cursor != 3 {
		t.Fatalf("caught up: %+v", page)
	}
	var hosts protocol.HostsResponse
	e.json(tok, "GET", "/v1/hosts", nil, &hosts)
	if len(hosts.Hosts) != 2 || hosts.Hosts[0] != (protocol.HostInfo{HostID: "h1", MaxHostSeq: 2}) {
		t.Fatalf("hosts: %+v", hosts)
	}

	// Another account sees nothing.
	other := e.keyed("b@example.com")
	if page := e.pull(other, 0, 10); len(page.Records) != 0 || page.Cursor != 0 {
		t.Fatalf("other account: %+v", page)
	}
}

func TestReplaceAndForgetCollect(t *testing.T) {
	e := newEnv(t, Config{})
	tok := e.keyed("a@example.com")
	g := hexID()
	e.push(tok, rec("h", 1, g, "replace", 100), rec("h", 2, g, "append", 100))
	e.push(tok, rec("h", 3, g, "replace", 100))
	page := e.pull(tok, 0, 10)
	if len(page.Records) != 1 || page.Records[0].HostSeq != 3 || page.Cursor != 3 {
		t.Fatalf("after replace: %+v", page)
	}
	forget := rec("h", 4, g, "forget", 20)
	e.push(tok, forget)
	page = e.pull(tok, 0, 10)
	if len(page.Records) != 1 || page.Records[0].ID != forget.ID {
		t.Fatalf("after forget only the tombstone stays: %+v", page)
	}
	// A late record for a forgotten group is ignored.
	if _, res, _ := e.push(tok, rec("h2", 1, g, "append", 10)); res.Accepted != 0 || res.Duplicates != 1 {
		t.Fatalf("after tombstone: %+v", res)
	}
	acc, _ := e.srv.Store().Account(context.Background(), 1)
	if acc.Bytes != 20+24 {
		t.Fatalf("bytes after GC: %d", acc.Bytes)
	}
}

func TestPushValidationAndQuota(t *testing.T) {
	e := newEnv(t, Config{MaxBytes: 1000})
	noKey := e.user("nokey@example.com")
	if st, _, perr := e.push(noKey, rec("h", 1, hexID(), "append", 10)); st != 409 || perr.Code != protocol.CodeKeyVersion ||
		!strings.Contains(perr.Message, "setup") {
		t.Fatalf("no key: %d %+v", st, perr)
	}
	tok := e.keyed("a@example.com")
	bad := []func(*protocol.Record){
		func(r *protocol.Record) { r.ID = "short" },
		func(r *protocol.Record) { r.Group = "zz" },
		func(r *protocol.Record) { r.Op = "delete" },
		func(r *protocol.Record) { r.Nonce = r.Nonce[:12] },
		func(r *protocol.Record) { r.HostSeq = 0 },
		func(r *protocol.Record) { r.HostID = "" },
		func(r *protocol.Record) { r.Ciphertext = nil },
	}
	for i, f := range bad {
		r := rec("h", 1, hexID(), "append", 10)
		f(&r)
		if st, _, perr := e.push(tok, r); st != 400 {
			t.Fatalf("bad %d: %d %+v", i, st, perr)
		}
	}
	r := rec("h", 1, hexID(), "append", 10)
	r.KeyVersion = 2
	if st, _, perr := e.push(tok, r); st != 409 || perr.Code != protocol.CodeKeyVersion {
		t.Fatalf("key version: %d %+v", st, perr)
	}
	if st, _, perr := e.push(tok, rec("h", 1, hexID(), "append", 900)); st != 200 {
		t.Fatalf("under quota: %d %+v", st, perr)
	}
	if st, _, perr := e.push(tok, rec("h", 2, hexID(), "append", 900)); st != 413 || perr.Code != protocol.CodeQuota {
		t.Fatalf("over quota: %d %+v", st, perr)
	}
	many := make([]protocol.Record, protocol.MaxPushRecords+1)
	for i := range many {
		many[i] = rec("h", int64(i+1), hexID(), "append", 1)
	}
	if st, _, perr := e.push(tok, many...); st != 413 || perr.Code != protocol.CodeTooLarge {
		t.Fatalf("too many: %d %+v", st, perr)
	}
}

func TestKeysVersioning(t *testing.T) {
	e := newEnv(t, Config{})
	tok := e.user("a@example.com")
	var keys protocol.KeysResponse
	e.json(tok, "GET", "/v1/keys", nil, &keys)
	if keys.Current != 0 || len(keys.Keys) != 0 {
		t.Fatalf("fresh: %+v", keys)
	}
	put := func(v int) (int, protocol.Error) {
		return e.json(tok, "PUT", "/v1/keys", protocol.PutKeyRequest{KeyCheck: protocol.KeyCheck{Version: v,
			Nonce: make([]byte, 24), Check: []byte{byte(v)}}}, nil)
	}
	if st, perr := put(2); st != 409 {
		t.Fatalf("skip a version: %d %+v", st, perr)
	}
	if st, perr := put(1); st != 204 {
		t.Fatalf("v1: %d %+v", st, perr)
	}
	if st, perr := put(1); st != 409 || perr.Code != protocol.CodeExists {
		t.Fatalf("v1 twice (second machine racing setup): %d %+v", st, perr)
	}
	e.push(tok, rec("h", 1, hexID(), "append", 10))
	if st, _ := put(2); st != 204 {
		t.Fatal("rotate")
	}
	e.json(tok, "GET", "/v1/keys", nil, &keys)
	if keys.Current != 2 || len(keys.Keys) != 2 || keys.Keys[1].Check[0] != 2 {
		t.Fatalf("after rotate: %+v", keys)
	}
	if st, _ := e.json(tok, "DELETE", "/v1/records?key_version_lt=2", nil, nil); st != 200 {
		t.Fatal("delete old")
	}
	if page := e.pull(tok, 0, 10); len(page.Records) != 0 || page.Cursor != 1 {
		t.Fatalf("after deleting v1 records: %+v", page)
	}
}

func TestPairingSingleUse(t *testing.T) {
	c := newClock()
	e := newEnv(t, Config{Now: c.Now})
	tok := e.keyed("a@example.com")
	second := e.token("a@example.com", "second")
	other := e.keyed("b@example.com")
	id := hexID()
	req := protocol.PairingRequest{ID: id, Nonce: make([]byte, 24), Wrapped: []byte("wrapped-key")}
	if st, perr := e.json(tok, "POST", "/v1/pairing", req, nil); st != 200 {
		t.Fatalf("create: %d %+v", st, perr)
	}
	if st, _ := e.json(other, "POST", "/v1/pairing/"+id+"/claim", struct{}{}, nil); st != 404 {
		t.Fatalf("another account claims: %d", st)
	}
	if st, _ := e.json("", "POST", "/v1/pairing/"+id+"/claim", struct{}{}, nil); st != 401 {
		t.Fatalf("claim without token: %d", st)
	}
	var claim protocol.ClaimResponse
	if st, perr := e.json(second, "POST", "/v1/pairing/"+id+"/claim", struct{}{}, &claim); st != 200 || string(claim.Wrapped) != "wrapped-key" {
		t.Fatalf("claim: %d %+v", st, perr)
	}
	if st, _ := e.json(second, "POST", "/v1/pairing/"+id+"/claim", struct{}{}, nil); st != 404 {
		t.Fatalf("second claim: %d", st)
	}
	// Offers expire after 10 minutes.
	id2 := hexID()
	req.ID = id2
	e.json(tok, "POST", "/v1/pairing", req, nil)
	c.Add(protocol.PairingTTL + time.Second)
	if st, perr := e.json(second, "POST", "/v1/pairing/"+id2+"/claim", struct{}{}, nil); st != 404 || !strings.Contains(perr.Message, "expired") {
		t.Fatalf("expired: %d %+v", st, perr)
	}
	// Claims are rate limited per account.
	for i := 0; ; i++ {
		st, perr := e.json(second, "POST", "/v1/pairing/"+hexID()+"/claim", struct{}{}, nil)
		if st == http.StatusTooManyRequests {
			break
		}
		if i > protocol.PairingClaims+1 {
			t.Fatalf("no rate limit: %d %+v", st, perr)
		}
	}
}

// TestSSENudge: a subscriber gets the cursor at once, then one event per
// accepted push, plus keepalives.
func TestSSENudge(t *testing.T) {
	e := newEnv(t, Config{KeepAlive: 50 * time.Millisecond})
	tok := e.keyed("a@example.com")
	e.push(tok, rec("h", 1, hexID(), "append", 10))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/v1/events", nil)
	req.Header.Set(protocol.HeaderProtocol, "1")
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %d %v", res.StatusCode, res.Header)
	}
	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	expect := func(want string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended before %q", want)
				}
				if l == want {
					return
				}
				if strings.HasPrefix(l, "data:") {
					t.Fatalf("got %q, want %q", l, want)
				}
			case <-timeout:
				t.Fatalf("no %q", want)
			}
		}
	}
	expect(`data: {"cursor":1}`)
	expect(": keepalive")
	// A duplicate push does not nudge; a new record does.
	e.push(tok, rec("h", 2, hexID(), "append", 10))
	expect(`data: {"cursor":2}`)
	// Another account's push does not reach this stream.
	other := e.keyed("b@example.com")
	e.push(other, rec("x", 1, hexID(), "append", 10))
	e.push(tok, rec("h", 3, hexID(), "append", 10))
	expect(`data: {"cursor":3}`)
}
