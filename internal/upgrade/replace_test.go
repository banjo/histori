package upgrade

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// stage writes body as a staged file in dir.
func stage(t *testing.T, dir, body string) string {
	t.Helper()
	p, err := writeStaged(dir, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stagedLeft(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, StagePrefix+"*"))
	return m
}

func TestReplaceOK(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "histori")
	write(t, target, "old", 0o750)
	ln := filepath.Join(t.TempDir(), "histori")
	if err := os.Symlink(target, ln); err != nil {
		t.Fatal(err)
	}
	var checked []string
	backup, err := Replace(target, stage(t, dir, "new"), func(p string) error {
		checked = append(checked, read(t, p))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, target); got != "new" {
		t.Errorf("target = %q", got)
	}
	if st, _ := os.Stat(target); st.Mode().Perm() != 0o750 {
		t.Errorf("mode %v", st.Mode())
	}
	if backup != filepath.Join(dir, ".histori.old") || read(t, backup) != "old" {
		t.Errorf("backup %s = %q", backup, read(t, backup))
	}
	if got := read(t, ln); got != "new" {
		t.Errorf("symlink reads %q", got)
	}
	if strings.Join(checked, ",") != "new,new" {
		t.Errorf("checked %v", checked)
	}
	if left := stagedLeft(t, dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestReplaceRollback(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "histori")
	write(t, target, "old", 0o755)
	n := 0
	_, err := Replace(target, stage(t, dir, "new"), func(string) error {
		n++
		if n == 2 {
			return errors.New("exit status 2")
		}
		return nil
	})
	var rb *RollbackError
	if !errors.As(err, &rb) {
		t.Fatalf("err = %v", err)
	}
	if got := read(t, target); got != "old" {
		t.Errorf("target = %q", got)
	}
	if left := stagedLeft(t, dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestReplaceStagedCheckFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "histori")
	write(t, target, "old", 0o755)
	_, err := Replace(target, stage(t, dir, "new"), func(string) error { return errors.New("bad") })
	if err == nil || !strings.Contains(err.Error(), "nothing changed") {
		t.Fatalf("err = %v", err)
	}
	if got := read(t, target); got != "old" {
		t.Errorf("target = %q", got)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("dir has %v", ents)
	}
}

func TestReplaceLinkFallback(t *testing.T) {
	old := link
	link = func(string, string) error { return errors.New("operation not permitted") }
	t.Cleanup(func() { link = old })
	dir := t.TempDir()
	target := filepath.Join(dir, "histori")
	write(t, target, "old", 0o700)
	backup, err := Replace(target, stage(t, dir, "new"), func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if read(t, backup) != "old" || read(t, target) != "new" {
		t.Errorf("backup %q target %q", read(t, backup), read(t, target))
	}
	if st, _ := os.Stat(backup); st.Mode().Perm() != 0o700 {
		t.Errorf("backup mode %v", st.Mode())
	}
}

func TestReplaceBackupOverwritten(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "histori")
	write(t, target, "v1", 0o755)
	ok := func(string) error { return nil }
	for _, body := range []string{"v2", "v3"} {
		if _, err := Replace(target, stage(t, dir, body), ok); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, filepath.Join(dir, BackupName)); got != "v2" {
		t.Errorf("backup = %q", got)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 {
		t.Errorf("dir has %v", ents)
	}
}

func TestCleanStale(t *testing.T) {
	dir := t.TempDir()
	oldF := stage(t, dir, "old")
	newF := stage(t, dir, "new")
	other := filepath.Join(dir, "histori")
	write(t, other, "keep", 0o755)
	past := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{oldF, other} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	CleanStale(dir, time.Now())
	if _, err := os.Stat(oldF); !errors.Is(err, os.ErrNotExist) {
		t.Error("stale staged file kept")
	}
	for _, p := range []string{newF, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed", p)
		}
	}
}
