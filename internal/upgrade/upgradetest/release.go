// Package upgradetest serves fake GitHub releases for upgrade tests: the
// releases/latest redirect, release downloads with checksums.txt and the
// API's release list, with a request log and knobs for failures.
package upgradetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/banjo/histori/internal/brand"
)

// Entry is one file in a fake archive.
type Entry struct {
	Name     string
	Body     string
	Type     byte // tar.TypeReg when zero
	Linkname string
}

// TarGz builds a .tar.gz from entries, in order.
func TarGz(t testing.TB, entries ...Entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.Type
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.Name, Mode: 0o755, Typeflag: typ, Linkname: e.Linkname}
		if typ == tar.TypeReg {
			h.Size = int64(len(e.Body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.Body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Archive is a release archive as the release workflow builds it: the
// binary, README.md and LICENSE at the root.
func Archive(t testing.TB, binary string) []byte {
	return TarGz(t, Entry{Name: "README.md", Body: "readme\n"}, Entry{Name: brand.Name, Body: binary}, Entry{Name: "LICENSE", Body: "MIT\n"})
}

// Release is one published (or draft) release.
type Release struct {
	// Tag is "v0.1.2".
	Tag string
	// Assets maps an asset name to its bytes; checksums.txt is generated
	// from them unless Checksums is set.
	Assets map[string][]byte
	// Checksums replaces the generated checksums.txt.
	Checksums string
	// Body is the release notes (Markdown) the API returns.
	Body              string
	Draft, Prerelease bool
}

// Server is a fake github.com plus api.github.com on one base URL.
type Server struct {
	*httptest.Server
	mu       sync.Mutex
	releases map[string]*Release
	log      []string
	agents   []string
	// Latest is the tag releases/latest redirects to ("" answers 404).
	Latest string
	// LatestStatus replaces the redirect with this status and no
	// Location (e.g. 200 for a changed page).
	LatestStatus int
	// NotesStatus makes the API's release list fail with this status
	// (403 also sets x-ratelimit-remaining: 0).
	NotesStatus int
}

// New starts a server; it is closed with the test.
func New(t testing.TB) *Server {
	s := &Server{releases: map[string]*Release{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Add publishes r.
func (s *Server) Add(r Release) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases[r.Tag] = &r
}

// Requests lists every request as "GET /path" (query included).
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.log...)
}

// UserAgents lists the User-Agent of every request.
func (s *Server) UserAgents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.agents...)
}

// Reset forgets the logged requests.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log, s.agents = nil, nil
}

// Count is the number of logged requests whose "GET /path" has prefix.
func (s *Server) Count(prefix string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

// Sum is the hex SHA-256 of b.
func Sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.log = append(s.log, r.Method+" "+r.URL.RequestURI())
	s.agents = append(s.agents, r.UserAgent())
	s.mu.Unlock()
	web := "/" + brand.Repo + "/releases/"
	switch {
	case r.URL.Path == web+"latest":
		s.latest(w)
	case strings.HasPrefix(r.URL.Path, web+"download/"):
		tag, asset, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, web+"download/"), "/")
		s.download(w, tag, asset)
	case r.URL.Path == "/repos/"+brand.Repo+"/releases":
		s.list(w)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) latest(w http.ResponseWriter) {
	s.mu.Lock()
	tag, status := s.Latest, s.LatestStatus
	s.mu.Unlock()
	switch {
	case status != 0:
		w.WriteHeader(status)
	case tag == "":
		w.WriteHeader(http.StatusNotFound)
	default:
		w.Header().Set("Location", "/"+brand.Repo+"/releases/tag/"+tag)
		w.WriteHeader(http.StatusFound)
	}
}

func (s *Server) download(w http.ResponseWriter, tag, asset string) {
	s.mu.Lock()
	rel, ok := s.releases[tag]
	s.mu.Unlock()
	if !ok || rel.Draft {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if asset == "checksums.txt" {
		if rel.Checksums != "" {
			fmt.Fprint(w, rel.Checksums)
			return
		}
		names := make([]string, 0, len(rel.Assets))
		for n := range rel.Assets {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Fprintf(w, "%s  %s\n", Sum(rel.Assets[n]), n)
		}
		return
	}
	b, ok := rel.Assets[asset]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_, _ = w.Write(b)
}

type apiRelease struct {
	TagName    string `json:"tag_name"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func (s *Server) list(w http.ResponseWriter) {
	s.mu.Lock()
	status := s.NotesStatus
	var out []apiRelease
	for _, r := range s.releases {
		out = append(out, apiRelease{TagName: r.Tag, Body: r.Body, Draft: r.Draft, Prerelease: r.Prerelease})
	}
	s.mu.Unlock()
	if status != 0 {
		if status == http.StatusForbidden {
			w.Header().Set("x-ratelimit-remaining", "0")
		}
		w.WriteHeader(status)
		fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
		return
	}
	// Newest first, like the API.
	sort.Slice(out, func(i, j int) bool { return out[i].TagName > out[j].TagName })
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
