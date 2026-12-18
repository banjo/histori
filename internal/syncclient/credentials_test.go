package syncclient

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCredentialFileMode(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HISTORI_CONFIG_DIR", dir)
	t.Setenv(EnvKeyring, StoreFile)
	t.Setenv(EnvToken, "")
	const srv = "https://histori.example.com"
	if _, err := LoadToken(srv); err != ErrNoCredential {
		t.Fatalf("empty: %v", err)
	}
	store, _, err := SaveToken(srv, "histori_tok")
	if err != nil || store != StoreFile {
		t.Fatal(store, err)
	}
	key := bytes.Repeat([]byte{7}, 32)
	if _, _, err := SaveKey(srv, AccountKey{Version: 2, Key: key}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "credentials"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", fi, err)
	}
	if tok, err := LoadToken(srv); err != nil || tok != "histori_tok" {
		t.Fatal(tok, err)
	}
	if k, err := LoadKey(srv); err != nil || k.Version != 2 || !bytes.Equal(k.Key, key) {
		t.Fatal(k, err)
	}
	t.Setenv(EnvToken, "override")
	if tok, _ := LoadToken(srv); tok != "override" {
		t.Fatal(tok)
	}
	t.Setenv(EnvToken, "")
	if err := DeleteToken(srv); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(srv); err != ErrNoCredential {
		t.Fatal(err)
	}
	if _, err := LoadKey(srv); err != nil {
		t.Fatal("key deleted with the token")
	}
}
