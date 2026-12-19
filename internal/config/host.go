package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/banjo/histori/internal/adapter"
)

// hostFile is stored next to (not inside) the index so a rebuilt index
// keeps the same host ID, and therefore the same session UIDs.
const hostFile = "host.json"

type hostRecord struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// NewUUID returns a random RFC 4122 v4 UUID.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// LoadHost returns this machine's host identity, creating it on first use.
// The display name is nameOverride, else the OS hostname.
func LoadHost(dataDir, nameOverride string) (adapter.Host, error) {
	p := filepath.Join(dataDir, hostFile)
	var rec hostRecord
	b, err := os.ReadFile(p)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &rec); err != nil || rec.ID == "" {
			return adapter.Host{}, fmt.Errorf("%s: corrupt host file", p)
		}
	case errors.Is(err, fs.ErrNotExist):
		rec.ID = NewUUID()
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return adapter.Host{}, err
		}
		b, _ := json.Marshal(rec)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return adapter.Host{}, err
		}
	default:
		return adapter.Host{}, err
	}
	name := nameOverride
	if name == "" {
		name = rec.Name
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	return adapter.Host{ID: rec.ID, Name: name}, nil
}

// DevIDKey returns the per-host HMAC key used for record IDs before an
// account key exists, creating it on first use.
func DevIDKey(dataDir string) ([]byte, error) {
	p := filepath.Join(dataDir, "dev-id.key")
	b, err := os.ReadFile(p)
	if err == nil && len(b) == 64 {
		return hex.DecodeString(string(b))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	return k, os.WriteFile(p, []byte(hex.EncodeToString(k)), 0o600)
}

// HostPath is the host file in dataDir (it may not exist yet).
func HostPath(dataDir string) string { return filepath.Join(dataDir, hostFile) }
