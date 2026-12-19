package index

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestHostsPlatformsRecent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	x, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	a := sess("abc1", "discord", "one")
	b := sess("abd2", "cron", "two")
	b.HostName = "laptop"
	b.StartedAt = t0.Add(time.Hour)
	for _, s := range []Change{{Session: a, Replace: true}, {Session: b, Replace: true}} {
		if _, err := x.Apply(ctx, s, Origin{SourceID: "src", Revision: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	x.Close()

	ro, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	hosts, err := ro.Hosts(ctx)
	if err != nil || !slices.Equal(hosts, []string{"laptop", "mini"}) {
		t.Fatalf("hosts %v %v", hosts, err)
	}
	plats, err := ro.Platforms(ctx)
	if err != nil || !slices.Equal(plats, []string{"cron", "discord"}) {
		t.Fatalf("platforms %v %v", plats, err)
	}
	rec, err := ro.Recent(ctx, "ab", 10)
	if err != nil || len(rec) != 2 || rec[0].NativeID != "abd2" {
		t.Fatalf("recent %+v %v", rec, err)
	}
	if rec, _ := ro.Recent(ctx, a.UID, 10); len(rec) != 1 || rec[0].UID != a.UID {
		t.Fatalf("by uid prefix: %+v", rec)
	}
	if rec, _ := ro.Recent(ctx, "zz", 10); len(rec) != 0 {
		t.Fatalf("no match: %+v", rec)
	}
	if _, err := ro.DB().ExecContext(ctx, `DELETE FROM sessions`); err == nil {
		t.Fatal("read-only index accepted a write")
	}
}

func TestOpenReadOnlyMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nodir")
	if _, err := OpenReadOnly(context.Background(), filepath.Join(dir, "index.db")); err == nil {
		t.Fatal("opened a missing index")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("created the directory: %v", err)
	}
}
