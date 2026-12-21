package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatesAndKeeps(t *testing.T) {
	path := filepath.Join(t.TempDir(), Name)
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.maxSize, w.keep = 10, 2
	for _, s := range []string{"aaaaaaaa\n", "bbbbbbbb\n", "cccccccc\n", "dddddddd\n"} {
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"": "dddddddd\n", ".1": "cccccccc\n", ".2": "bbbbbbbb\n"} {
		b, err := os.ReadFile(path + name)
		if err != nil || string(b) != want {
			t.Errorf("%s%s = %q, %v; want %q", Name, name, b, err, want)
		}
	}
	if _, err := os.Stat(path + ".3"); err == nil {
		t.Error("kept more than 2 rotated files")
	}
}

func TestFollowsRotationByOtherProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), Name)
	a, _ := Open(path)
	b, _ := Open(path)
	defer a.Close()
	defer b.Close()
	a.maxSize = 10
	a.Write([]byte("aaaaaaaa\n"))
	a.Write([]byte("bbbbbbbb\n")) // rotates
	b.Write([]byte("from b\n"))
	got, _ := os.ReadFile(path)
	if string(got) != "bbbbbbbb\nfrom b\n" {
		t.Errorf("current file = %q", got)
	}
}

func TestTruncateOver(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "watch.log")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(strings.Repeat("x", 20))
	if err := TruncateOver(f, path, 100); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.Stat(); st.Size() != 20 {
		t.Fatalf("truncated below max: size %d", st.Size())
	}
	if err := TruncateOver(f, path, 10); err != nil {
		t.Fatal(err)
	}
	f.WriteString("new\n")
	if b, _ := os.ReadFile(path); string(b) != "new\n" {
		t.Errorf("watch.log = %q", b)
	}
	if b, _ := os.ReadFile(path + ".1"); len(b) != 20 {
		t.Errorf("watch.log.1 has %d bytes, want 20", len(b))
	}
	// A file that is not the one at path is left alone.
	other, _ := os.Create(filepath.Join(dir, "other"))
	defer other.Close()
	other.WriteString(strings.Repeat("y", 20))
	if err := TruncateOver(other, path, 10); err != nil {
		t.Fatal(err)
	}
	if st, _ := other.Stat(); st.Size() != 20 {
		t.Error("truncated a file that is not at path")
	}
}
