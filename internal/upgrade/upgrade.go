// Package upgrade replaces a release-installed histori with another GitHub
// release: it finds the latest version, downloads and verifies the archive
// against the release's checksums.txt, swaps the binary atomically with a
// backup, and tells which tool owns a binary it must not replace. It has
// no CLI dependency; cmd/histori wires flags, prompts and the service.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/banjo/histori/internal/brand"
)

// Timeouts of one request when the caller's context has none shorter.
const (
	LookupTimeout   = 10 * time.Second
	DownloadTimeout = 5 * time.Minute
)

// Version is a release version vMAJOR.MINOR.PATCH.
type Version struct{ Major, Minor, Patch int }

var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// ParseVersion reads "v0.1.2" or "0.1.2"; anything else (pre-releases
// included) is an error.
func ParseVersion(s string) (Version, error) {
	m := versionRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, fmt.Errorf("%q is not a version like v0.1.2", s)
	}
	var v Version
	for i, p := range []*int{&v.Major, &v.Minor, &v.Patch} {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return Version{}, fmt.Errorf("%q is not a version like v0.1.2", s)
		}
		*p = n
	}
	return v, nil
}

// String is the tag form, "v0.1.2".
func (v Version) String() string { return fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Number is the form in asset names, "0.1.2".
func (v Version) Number() string { return strings.TrimPrefix(v.String(), "v") }

// Compare returns -1, 0 or 1.
func (v Version) Compare(o Version) int {
	for _, d := range [][2]int{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		switch {
		case d[0] < d[1]:
			return -1
		case d[0] > d[1]:
			return 1
		}
	}
	return 0
}

// Less reports v < o.
func (v Version) Less(o Version) bool { return v.Compare(o) < 0 }

// AssetName is the release archive for a platform:
// histori_0.1.2_linux_amd64.tar.gz.
func AssetName(v Version, goos, goarch string) string {
	return fmt.Sprintf("%s_%s_%s_%s.tar.gz", brand.Name, v.Number(), goos, goarch)
}

// Source is where releases come from: GitHub, a mirror with the same
// layout, or a test server.
type Source struct {
	// Web serves /<Repo>/releases/latest and
	// /<Repo>/releases/download/<tag>/<asset> (default https://github.com).
	Web string
	// API serves /repos/<Repo>/releases (default https://api.github.com).
	API string
	// Repo is "owner/name" (default brand.Repo).
	Repo string
	// UserAgent is sent with every request; nothing else identifies the
	// caller.
	UserAgent string
	// Client is the HTTP client (nil: proxies from the environment, the
	// timeouts above).
	Client *http.Client
}

// ErrNoRelease means the tag has no published release.
var ErrNoRelease = errors.New("no such release")

// ReachError is a failed request: the host did not answer, or answered
// with an error status.
type ReachError struct {
	URL    string
	Status int // 0 when there was no answer
	Err    error
}

func (e *ReachError) Error() string { return fmt.Sprintf("cannot reach %s: %v", e.URL, e.Err) }
func (e *ReachError) Unwrap() error { return e.Err }

func (s Source) web() string {
	return strings.TrimRight(firstNonEmpty(s.Web, "https://github.com"), "/")
}
func (s Source) api() string {
	return strings.TrimRight(firstNonEmpty(s.API, "https://api.github.com"), "/")
}
func (s Source) repo() string { return firstNonEmpty(s.Repo, brand.Repo) }

// ReleasesURL is the human page listing the releases.
func (s Source) ReleasesURL() string { return s.web() + "/" + s.repo() + "/releases" }

func (s Source) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Transport: http.DefaultTransport}
}

// get sends a GET with the user agent; follow=false returns redirects
// as they are. The caller closes the body of a non-nil response.
func (s Source) get(ctx context.Context, u string, follow bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &ReachError{URL: u, Err: err}
	}
	if s.UserAgent != "" {
		req.Header.Set("User-Agent", s.UserAgent)
	}
	c := s.client()
	if !follow {
		cc := *c
		cc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c = &cc
	}
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, &ReachError{URL: u, Err: err}
	}
	return resp, nil
}

// statusError drains and closes resp and describes its status.
func statusError(u string, resp *http.Response) error {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	return &ReachError{URL: u, Status: resp.StatusCode, Err: errors.New(resp.Status)}
}

// Latest finds the newest release through the releases/latest redirect,
// which has no API rate limit.
func (s Source) Latest(ctx context.Context) (Version, error) {
	ctx, cancel := context.WithTimeout(ctx, LookupTimeout)
	defer cancel()
	u := s.ReleasesURL() + "/latest"
	resp, err := s.get(ctx, u, false)
	if err != nil {
		return Version{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	loc := resp.Header.Get("Location")
	if resp.StatusCode < 300 || resp.StatusCode > 399 || loc == "" {
		if resp.StatusCode >= 400 {
			return Version{}, &ReachError{URL: u, Status: resp.StatusCode, Err: errors.New(resp.Status)}
		}
		return Version{}, fmt.Errorf("%s answered %s without a redirect to a release; pass --version vX.Y.Z", u, resp.Status)
	}
	lu, err := url.Parse(loc)
	if err != nil {
		return Version{}, fmt.Errorf("%s redirected to %q: %w; pass --version vX.Y.Z", u, loc, err)
	}
	_, tag, ok := strings.Cut(lu.Path, "/releases/tag/")
	if !ok {
		return Version{}, fmt.Errorf("%s redirected to %s, not to a release tag; pass --version vX.Y.Z", u, loc)
	}
	v, err := ParseVersion(strings.Trim(tag, "/"))
	if err != nil {
		return Version{}, fmt.Errorf("%s redirected to %s: %w", u, loc, err)
	}
	return v, nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
