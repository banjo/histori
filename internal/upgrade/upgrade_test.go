package upgrade

import (
	"archive/tar"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/upgrade/upgradetest"
)

func src(s *upgradetest.Server) Source {
	return Source{Web: s.URL, API: s.URL, UserAgent: "histori/v0.1.1"}
}

func TestParseVersion(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{{"v0.1.2", "v0.1.2"}, {"0.1.2", "v0.1.2"}, {"v10.0.33", "v10.0.33"}, {"v0.1", ""}, {"v0.1.2-rc.1", ""}, {"x", ""}, {"", ""}} {
		v, err := ParseVersion(tc.in)
		switch {
		case tc.want == "" && err == nil:
			t.Errorf("ParseVersion(%q) = %v, want an error", tc.in, v)
		case tc.want != "" && (err != nil || v.String() != tc.want):
			t.Errorf("ParseVersion(%q) = %v, %v; want %s", tc.in, v, err, tc.want)
		}
	}
	a, _ := ParseVersion("v0.1.10")
	b, _ := ParseVersion("v0.2.0")
	if !a.Less(b) || b.Less(a) || a.Compare(a) != 0 {
		t.Error("Compare is wrong")
	}
	if got := AssetName(a, "linux", "amd64"); got != "histori_0.1.10_linux_amd64.tar.gz" {
		t.Errorf("AssetName = %s", got)
	}
}

func TestLatestRedirect(t *testing.T) {
	s := upgradetest.New(t)
	s.Latest = "v0.1.2"
	v, err := src(s).Latest(context.Background())
	if err != nil || v.String() != "v0.1.2" {
		t.Fatalf("Latest = %v, %v", v, err)
	}
	if got := s.Requests(); len(got) != 1 || got[0] != "GET /banjo/histori/releases/latest" {
		t.Errorf("requests %v", got)
	}
	if ua := s.UserAgents(); ua[0] != "histori/v0.1.1" {
		t.Errorf("user agent %q", ua[0])
	}
}

func TestLatestNoLocation(t *testing.T) {
	s := upgradetest.New(t)
	s.LatestStatus = http.StatusOK
	_, err := src(s).Latest(context.Background())
	if err == nil || !strings.Contains(err.Error(), s.URL+"/banjo/histori/releases/latest") || !strings.Contains(err.Error(), "--version") {
		t.Fatalf("err = %v", err)
	}
	s.LatestStatus = http.StatusInternalServerError
	_, err = src(s).Latest(context.Background())
	var re *ReachError
	if !errors.As(err, &re) || re.Status != 500 || !strings.HasPrefix(err.Error(), "cannot reach ") {
		t.Fatalf("err = %v", err)
	}
}

// closedURL is a local address nothing listens on.
func closedURL(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := "http://" + l.Addr().String()
	l.Close()
	return u
}

func TestUnreachable(t *testing.T) {
	u := closedURL(t)
	s := Source{Web: u, API: u}
	_, err := s.Latest(context.Background())
	if err == nil || !strings.HasPrefix(err.Error(), "cannot reach "+u+"/banjo/histori/releases/latest: ") {
		t.Fatalf("Latest err = %v", err)
	}
	dir := t.TempDir()
	_, err = s.Fetch(context.Background(), Version{0, 1, 2}, "linux", "amd64", dir)
	if err == nil || !strings.HasPrefix(err.Error(), "cannot reach "+u+"/banjo/histori/releases/download/v0.1.2/checksums.txt: ") {
		t.Fatalf("Fetch err = %v", err)
	}
	assertEmpty(t, dir)
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Errorf("%s is not empty: %v", dir, ents)
	}
}

func release(t *testing.T, s *upgradetest.Server, tag string, archive []byte) {
	t.Helper()
	v, err := ParseVersion(tag)
	if err != nil {
		t.Fatal(err)
	}
	s.Add(upgradetest.Release{Tag: tag, Assets: map[string][]byte{
		AssetName(v, "linux", "amd64"):  archive,
		AssetName(v, "darwin", "arm64"): upgradetest.Archive(t, "wrong platform"),
		"install.sh":                    []byte("#!/bin/sh\n"),
	}})
}

func TestFetchGolden(t *testing.T) {
	s := upgradetest.New(t)
	release(t, s, "v0.1.2", upgradetest.Archive(t, "new binary"))
	dir := t.TempDir()
	staged, err := src(s).Fetch(context.Background(), Version{0, 1, 2}, "linux", "amd64", dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(staged)
	if err != nil || string(b) != "new binary" {
		t.Fatalf("staged = %q, %v", b, err)
	}
	if !strings.HasPrefix(staged, dir+"/"+StagePrefix) {
		t.Errorf("staged at %s", staged)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("extracted more than the binary: %v", ents)
	}
	want := []string{"GET /banjo/histori/releases/download/v0.1.2/checksums.txt", "GET /banjo/histori/releases/download/v0.1.2/histori_0.1.2_linux_amd64.tar.gz"}
	if got := s.Requests(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests %v", got)
	}
	for _, ua := range s.UserAgents() {
		if ua != "histori/v0.1.1" {
			t.Errorf("user agent %q", ua)
		}
	}
}

func TestFetchChecksumMismatch(t *testing.T) {
	s := upgradetest.New(t)
	arch := upgradetest.Archive(t, "new binary")
	asset := "histori_0.1.2_linux_amd64.tar.gz"
	s.Add(upgradetest.Release{Tag: "v0.1.2", Assets: map[string][]byte{asset: arch},
		Checksums: strings.Repeat("ab", 32) + "  " + asset + "\n"})
	dir := t.TempDir()
	_, err := src(s).Fetch(context.Background(), Version{0, 1, 2}, "linux", "amd64", dir)
	want := "checksum mismatch for " + asset + ": got " + upgradetest.Sum(arch) + ", checksums.txt says " + strings.Repeat("ab", 32) + "; nothing changed"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
	assertEmpty(t, dir)
}

func TestFetchNoPlatformLine(t *testing.T) {
	s := upgradetest.New(t)
	release(t, s, "v0.1.2", upgradetest.Archive(t, "x"))
	dir := t.TempDir()
	_, err := src(s).Fetch(context.Background(), Version{0, 1, 2}, "freebsd", "riscv64", dir)
	if err == nil || err.Error() != "no histori build for freebsd/riscv64 in v0.1.2" {
		t.Fatalf("err = %v", err)
	}
	assertEmpty(t, dir)
}

func TestFetchNoRelease404(t *testing.T) {
	s := upgradetest.New(t)
	dir := t.TempDir()
	_, err := src(s).Fetch(context.Background(), Version{9, 9, 9}, "linux", "amd64", dir)
	if !errors.Is(err, ErrNoRelease) || err.Error() != "no release v9.9.9 ("+s.URL+"/banjo/histori/releases)" {
		t.Fatalf("err = %v", err)
	}
	if n := len(s.Requests()); n != 1 {
		t.Errorf("%d requests", n)
	}
	assertEmpty(t, dir)
}

func TestFetchSymlinkEntryRejected(t *testing.T) {
	s := upgradetest.New(t)
	arch := upgradetest.TarGz(t,
		upgradetest.Entry{Name: "histori", Type: tar.TypeSymlink, Linkname: "/bin/sh"},
		upgradetest.Entry{Name: "sub/histori", Body: "nested"},
		upgradetest.Entry{Name: "README.md", Body: "r"})
	release(t, s, "v0.1.2", arch)
	dir := t.TempDir()
	_, err := src(s).Fetch(context.Background(), Version{0, 1, 2}, "linux", "amd64", dir)
	if err == nil || err.Error() != "histori_0.1.2_linux_amd64.tar.gz has no histori binary" {
		t.Fatalf("err = %v", err)
	}
	assertEmpty(t, dir)

	// "./histori" is the same root entry.
	release(t, s, "v0.1.3", upgradetest.TarGz(t, upgradetest.Entry{Name: "./histori", Body: "dot"}))
	staged, err := src(s).Fetch(context.Background(), Version{0, 1, 3}, "linux", "amd64", dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(staged); string(b) != "dot" {
		t.Errorf("staged %q", b)
	}
}

func TestFetchServerError(t *testing.T) {
	s := upgradetest.New(t)
	release(t, s, "v0.1.2", upgradetest.Archive(t, "x"))
	s.Add(upgradetest.Release{Tag: "v0.1.3", Checksums: upgradetest.Sum([]byte("y")) + "  histori_0.1.3_linux_amd64.tar.gz\n"})
	dir := t.TempDir()
	_, err := src(s).Fetch(context.Background(), Version{0, 1, 3}, "linux", "amd64", dir)
	if err == nil || !strings.HasPrefix(err.Error(), "cannot reach "+s.URL+"/banjo/histori/releases/download/v0.1.3/histori_0.1.3_linux_amd64.tar.gz: 404") {
		t.Fatalf("err = %v", err)
	}
	assertEmpty(t, dir)
}
