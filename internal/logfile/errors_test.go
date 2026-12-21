package logfile

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestErrors(t *testing.T) {
	p := filepath.Join(t.TempDir(), Name)
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	since := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	n, last, err := Errors(p, since)
	if err != nil || n != 0 || last != nil {
		t.Fatalf("missing log: %d %v %v", n, last, err)
	}

	write(p+".1", `time=2026-12-20T11:00:00Z level=ERROR msg="sync failed" cmd=watch pid=1 err=old
time=2026-12-20T13:00:00Z level=ERROR msg="sync failed" cmd=watch pid=1 err="server: internal error (500 internal)"
`)
	write(p, `time=2026-12-20T14:00:00Z level=INFO msg=ingest cmd=watch pid=1 sessions=2
time=2026-12-20T15:00:00.5+01:00 level=ERROR msg="command failed" cmd="sync status" pid=2 err="dial tcp: \"x\" refused"
not a log line
`)
	n, last, err = Errors(p, since)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("n = %d, want 2 (the 11:00 error is before since)", n)
	}
	want := Entry{Time: time.Date(2026, 12, 20, 14, 0, 0, 5e8, time.UTC), Cmd: "sync status", Msg: "command failed", Err: `dial tcp: "x" refused`}
	if last == nil || !last.Time.Equal(want.Time) || last.Cmd != want.Cmd || last.Msg != want.Msg || last.Err != want.Err {
		t.Errorf("last = %+v, want %+v", last, want)
	}

	// The current file reaches back past since: the rotated one is not read.
	write(p, "time=2026-12-20T11:30:00Z level=INFO msg=ingest\n"+`time=2026-12-20T15:00:00Z level=ERROR msg="ingest failed" err=x`+"\n")
	if n, _, _ := Errors(p, since); n != 1 {
		t.Errorf("n = %d, want 1", n)
	}
}
