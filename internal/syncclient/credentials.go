package syncclient

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/zalando/go-keyring"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
)

// Secrets of a device: the device token and the account master key, per
// server URL. They live in the OS keyring, or (no keyring, or
// HISTORI_KEYRING=file) in a 0600 credentials file in the config dir.

// Credential stores.
const (
	StoreKeyring = "keyring"
	StoreFile    = "file"
)

// EnvKeyring set to "file" skips the OS keyring; EnvToken overrides the
// stored token.
var (
	EnvKeyring = brand.Env("KEYRING")
	EnvToken   = brand.Env("TOKEN")
)

// ErrNoCredential is returned when nothing is stored.
var ErrNoCredential = errors.New("no credential stored")

const keyringTimeout = 5 * time.Second

func withTimeout(fn func() error) error {
	ctx, cancel := context.WithTimeout(context.Background(), keyringTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return errors.New("the OS keyring did not answer")
	}
}

// CredentialsPath is the file store: <config dir>/credentials.
func CredentialsPath() (string, error) {
	return filepath.Join(config.ConfigDir(), "credentials"), nil
}

type credFile struct {
	Secrets map[string]string `toml:"secrets"`
}

func readCreds() (credFile, string, error) {
	p, err := CredentialsPath()
	if err != nil {
		return credFile{}, "", err
	}
	var c credFile
	if _, err := toml.DecodeFile(p, &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return credFile{}, p, fmt.Errorf("%s: %w", p, err)
	}
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	return c, p, nil
}

func writeCreds(c credFile, p string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("# " + brand.Name + " device secrets, used when no OS keyring is available. Keep this file private.\n")
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func fileOnly() bool { return os.Getenv(EnvKeyring) == StoreFile }

// save stores a secret under name: in the keyring when there is one, else
// in the file. It returns the store used and, on fallback, why.
func save(name, secret string) (store, fallback string, err error) {
	if !fileOnly() {
		kerr := withTimeout(func() error { return keyring.Set(brand.KeyringService, name, secret) })
		if kerr == nil {
			return StoreKeyring, "", nil
		}
		fallback = kerr.Error()
	} else {
		fallback = EnvKeyring + "=file"
	}
	c, p, err := readCreds()
	if err != nil {
		return "", "", err
	}
	c.Secrets[name] = secret
	if err := writeCreds(c, p); err != nil {
		return "", "", err
	}
	return StoreFile, fallback, nil
}

func load(name string) (string, error) {
	if !fileOnly() {
		var v string
		err := withTimeout(func() error {
			var err error
			v, err = keyring.Get(brand.KeyringService, name)
			return err
		})
		if err == nil {
			return v, nil
		}
	}
	c, _, err := readCreds()
	if err != nil {
		return "", err
	}
	if v := c.Secrets[name]; v != "" {
		return v, nil
	}
	return "", ErrNoCredential
}

func remove(name string) error {
	if !fileOnly() {
		// Not found, or no keyring at all: the file may still hold it.
		_ = withTimeout(func() error { return keyring.Delete(brand.KeyringService, name) })
	}
	c, p, err := readCreds()
	if err != nil {
		return err
	}
	if _, ok := c.Secrets[name]; !ok {
		return nil
	}
	delete(c.Secrets, name)
	return writeCreds(c, p)
}

func tokenName(server string) string { return "token:" + server }
func keyName(server string) string   { return "amk:" + server }

// SaveToken stores the device token for a server.
func SaveToken(server, token string) (store, fallback string, err error) {
	return save(tokenName(server), token)
}

// LoadToken returns the device token for a server; $HISTORI_TOKEN wins.
func LoadToken(server string) (string, error) {
	if t := os.Getenv(EnvToken); t != "" {
		return t, nil
	}
	return load(tokenName(server))
}

// DeleteToken forgets the device token of a server.
func DeleteToken(server string) error { return remove(tokenName(server)) }

// AccountKey is the account master key and its version.
type AccountKey struct {
	Version int
	Key     []byte
}

// SaveKey stores the account master key for a server.
func SaveKey(server string, k AccountKey) (store, fallback string, err error) {
	return save(keyName(server), strconv.Itoa(k.Version)+":"+hex.EncodeToString(k.Key))
}

// LoadKey returns the account master key for a server.
func LoadKey(server string) (AccountKey, error) {
	v, err := load(keyName(server))
	if err != nil {
		return AccountKey{}, err
	}
	ver, h, ok := strings.Cut(v, ":")
	n, err1 := strconv.Atoi(ver)
	key, err2 := hex.DecodeString(h)
	if !ok || err1 != nil || err2 != nil || n < 1 {
		return AccountKey{}, errors.New("the stored account key is malformed; run " + brand.Name + " setup --recovery")
	}
	return AccountKey{Version: n, Key: key}, nil
}

// DeleteKey forgets the account master key of a server.
func DeleteKey(server string) error { return remove(keyName(server)) }
