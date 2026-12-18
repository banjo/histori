package hermestest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFixtureBuilds(t *testing.T) {
	if err := os.MkdirAll(t.TempDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := Create(filepath.Join(t.TempDir(), "state.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n)
	if n != 13 {
		t.Fatalf("sessions = %d", n)
	}
	var rev string
	db.QueryRow(`SELECT value FROM state_meta WHERE key='sessions_list_revision'`).Scan(&rev)
	if rev == "" {
		t.Fatal("triggers did not run")
	}
}
