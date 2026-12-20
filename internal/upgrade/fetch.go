package upgrade

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/banjo/histori/internal/brand"
)

// Size limits of what Fetch reads.
const (
	maxChecksums = 64 << 10
	maxArchive   = 64 << 20
	maxBinary    = 128 << 20
)

// StagePrefix starts the name of a downloaded binary waiting to be
// swapped in, next to the target.
const StagePrefix = "." + brand.Name + ".new-"

// NoReleaseError means the tag has no published release (its
// checksums.txt is missing).
type NoReleaseError struct {
	Version  Version
	Releases string
}

func (e *NoReleaseError) Error() string {
	return fmt.Sprintf("no release %s (%s)", e.Version, e.Releases)
}

// Is makes errors.Is(err, ErrNoRelease) true.
func (e *NoReleaseError) Is(target error) bool { return target == ErrNoRelease }

// DownloadURL is where a release asset lives.
func (s Source) DownloadURL(v Version, asset string) string {
	return s.ReleasesURL() + "/download/" + v.String() + "/" + asset
}

// Fetch downloads the release archive of v for goos/goarch, checks its
// SHA-256 against the release's checksums.txt and extracts the histori
// binary into dir as a new StagePrefix file (mode 0o700, synced). It
// returns that file's path; on error nothing is left in dir.
func (s Source) Fetch(ctx context.Context, v Version, goos, goarch, dir string) (string, error) {
	asset := AssetName(v, goos, goarch)
	sums, err := s.download(ctx, v, "checksums.txt", maxChecksums, LookupTimeout)
	if err != nil {
		var re *ReachError
		if errors.As(err, &re) && re.Status == http.StatusNotFound {
			return "", &NoReleaseError{Version: v, Releases: s.ReleasesURL()}
		}
		return "", err
	}
	want, ok := checksumFor(sums, asset)
	if !ok {
		return "", fmt.Errorf("no %s build for %s/%s in %s", brand.Name, goos, goarch, v)
	}
	archive, err := s.download(ctx, v, asset, maxArchive, DownloadTimeout)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(archive)
	if got := hex.EncodeToString(sum[:]); got != want {
		return "", fmt.Errorf("checksum mismatch for %s: got %s, checksums.txt says %s; nothing changed", asset, got, want)
	}
	return extract(archive, asset, dir)
}

// download reads one release asset fully, up to limit bytes.
func (s Source) download(ctx context.Context, v Version, asset string, limit int64, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u := s.DownloadURL(v, asset)
	resp, err := s.get(ctx, u, true)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(u, resp)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, &ReachError{URL: u, Err: err}
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", u, limit)
	}
	return b, nil
}

// checksumFor finds asset's digest in sha256sum output ("<hex>  <name>",
// or "<hex> *<name>" in binary mode).
func checksumFor(sums []byte, asset string) (string, bool) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == asset && len(f[0]) == sha256.Size*2 {
			return strings.ToLower(f[0]), true
		}
	}
	return "", false
}

// extract writes the regular file named histori at the archive's root to
// a new staged file in dir.
func extract(archive []byte, asset, dir string) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return "", fmt.Errorf("%s: %w", asset, err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("%s has no %s binary", asset, brand.Name)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", asset, err)
		}
		if path.Clean(strings.TrimPrefix(h.Name, "./")) != brand.Name || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxBinary {
			return "", fmt.Errorf("%s: the %s binary is larger than %d bytes", asset, brand.Name, maxBinary)
		}
		return writeStaged(dir, io.LimitReader(tr, maxBinary))
	}
}

// writeStaged copies r to a new StagePrefix file in dir and syncs it.
func writeStaged(dir string, r io.Reader) (string, error) {
	f, err := os.CreateTemp(dir, StagePrefix+"*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Chmod(0o700)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}
