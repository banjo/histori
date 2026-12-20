package upgrade

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCache(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, CacheFile)
	if _, ok := LoadCache(path); ok {
		t.Fatal("loaded a missing cache")
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	c := Cache{}.Checked(now, Version{0, 1, 2}, nil)
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	got, ok := LoadCache(path)
	if !ok || got.Latest != "v0.1.2" || !got.CheckedAt.Equal(now) || got.Error != "" {
		t.Fatalf("loaded %+v %v", got, ok)
	}
	if got.Stale(now.Add(23*time.Hour)) || !got.Stale(now.Add(24*time.Hour)) {
		t.Error("success TTL is not a day")
	}
	failed := got.Checked(now, Version{}, errors.New("timeout"))
	if failed.Latest != "v0.1.2" || failed.Error != "timeout" {
		t.Errorf("failed check %+v", failed)
	}
	if failed.Stale(now.Add(59*time.Minute)) || !failed.Stale(now.Add(time.Hour)) {
		t.Error("failure TTL is not an hour")
	}
	if !got.Stale(now.Add(-2 * time.Hour)) {
		t.Error("a check from the future is trusted")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("dir has %v", ents)
	}

	missing := filepath.Join(dir, "nope", CacheFile)
	if err := c.Save(missing); !errors.Is(err, ErrNoDataDir) {
		t.Errorf("save into a missing dir: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Error("created the dir")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadCache(path); ok {
		t.Error("loaded a broken cache")
	}
}
