package crypto

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/banjo/histori/internal/brand"
)

// NonceSize is the XChaCha20-Poly1305 nonce size (24 bytes): random
// nonces are safe at this size.
const NonceSize = chacha20poly1305.NonceSizeX

// ErrOpen is returned when a ciphertext does not authenticate: a wrong
// key, a tampered ciphertext or mismatching associated data.
var ErrOpen = errors.New("crypto: message authentication failed")

// Seal encrypts plaintext under key with a fresh random nonce, binding aad.
func Seal(key, plaintext, aad []byte) (nonce, ciphertext []byte, err error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return nonce, aead.Seal(nil, nonce, plaintext, aad), nil
}

// Open decrypts and authenticates a sealed message.
func Open(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	if len(nonce) != NonceSize {
		return nil, ErrOpen
	}
	pt, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrOpen
	}
	return pt, nil
}

// RecordAAD binds a record's ciphertext to its ID, host and key version,
// so the server cannot swap ciphertexts between records.
func RecordAAD(id, hostID string, keyVersion int) []byte {
	return []byte(id + "\x00" + hostID + "\x00" + strconv.Itoa(keyVersion))
}

// KeyCheck seals a fixed plaintext under a key version's encryption key.
// Stored on the server, it lets a device verify a recovered or paired key
// before writing anything.
func KeyCheck(k Keys) (nonce, ct []byte, err error) {
	return Seal(k.Enc, []byte(brand.KeyCheckPlaintext), keyCheckAAD(k.Version))
}

// VerifyKeyCheck reports whether a key check opens under k.
func VerifyKeyCheck(k Keys, nonce, ct []byte) error {
	pt, err := Open(k.Enc, nonce, ct, keyCheckAAD(k.Version))
	if err != nil || string(pt) != brand.KeyCheckPlaintext {
		return ErrKeyMismatch
	}
	return nil
}

// ErrKeyMismatch is returned when a key does not match the account.
var ErrKeyMismatch = errors.New("key does not match account")

func keyCheckAAD(version int) []byte { return []byte(fmt.Sprintf("key_check\x00%d", version)) }
