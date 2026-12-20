package upgrade

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// CacheFile is the last release check, in the data dir.
const CacheFile = "upgrade-check.json"

// How long a check is trusted: a day after a success, an hour after a
// failure (so an offline machine asks at most once an hour).
const (
	CacheTTL       = 24 * time.Hour
	CacheFailedTTL = time.Hour
)

// Cache is the last release check.
type Cache struct {
	CheckedAt time.Time `json:"checked_at"`
	// Latest is the newest release seen ("" if none was ever seen).
	Latest string `json:"latest,omitempty"`
	// Error is why the last check failed ("" if it worked).
	Error string `json:"error,omitempty"`
}

// LoadCache reads the cache; ok is false when there is none (or it is
// unreadable).
func LoadCache(path string) (c Cache, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Cache{}, false
	}
	if err := json.Unmarshal(b, &c); err != nil || c.CheckedAt.IsZero() {
		return Cache{}, false
	}
	return c, true
}

// Stale reports whether the cache is too old to trust at now.
func (c Cache) Stale(now time.Time) bool {
	ttl := CacheTTL
	if c.Error != "" {
		ttl = CacheFailedTTL
	}
	return c.CheckedAt.IsZero() || now.Sub(c.CheckedAt) >= ttl || now.Before(c.CheckedAt.Add(-time.Hour))
}

// ErrNoDataDir means the cache was not written because its directory
// does not exist (status never creates it).
var ErrNoDataDir = errors.New("the data dir does not exist")

// Save writes the cache atomically (mode 0o600), only if its directory
// exists.
func (c Cache) Save(path string) error {
	dir := filepath.Dir(path)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ErrNoDataDir
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+CacheFile+"-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Checked is the cache after a check at now that found latest or failed
// with err; a failure keeps the last release seen.
func (c Cache) Checked(now time.Time, latest Version, err error) Cache {
	if err != nil {
		return Cache{CheckedAt: now, Latest: c.Latest, Error: err.Error()}
	}
	return Cache{CheckedAt: now, Latest: latest.String()}
}
