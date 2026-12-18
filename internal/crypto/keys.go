// Package crypto holds histori's end-to-end encryption: the account master
// key (AMK), its HKDF subkeys, XChaCha20-Poly1305 sealing, the key check,
// the BIP39 recovery key and the one-time pairing code. The server only
// ever sees ciphertext and values derived through one-way functions.
package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"

	"golang.org/x/crypto/hkdf"
)

// KeySize is the size of the AMK and every subkey.
const KeySize = 32

// AMK is the account master key: 32 random bytes, generated on the first
// device and never sent to the server in the clear.
type AMK [KeySize]byte

// NewAMK generates a fresh random AMK.
func NewAMK() (AMK, error) {
	var k AMK
	if _, err := io.ReadFull(rand.Reader, k[:]); err != nil {
		return k, err
	}
	return k, nil
}

// AMKFromBytes copies b into an AMK.
func AMKFromBytes(b []byte) (AMK, error) {
	var k AMK
	if len(b) != KeySize {
		return k, errors.New("crypto: account key must be 32 bytes")
	}
	copy(k[:], b)
	return k, nil
}

// HKDF info labels. Changing one re-keys everything derived from it.
const (
	infoEnc = "histori/v1/record-encryption"
	infoID  = "histori/v1/record-id"
	infoGrp = "histori/v1/record-group"
)

// Derive returns HKDF-SHA256(secret, info) of n bytes.
func Derive(secret []byte, info string, n int) []byte {
	out := make([]byte, n)
	r := hkdf.New(sha256.New, secret, nil, []byte(info))
	if _, err := io.ReadFull(r, out); err != nil {
		panic(err) // only fails when n is absurdly large
	}
	return out
}

// Keys are the subkeys of one AMK version.
type Keys struct {
	Version int
	Enc     []byte // seals record plaintext
	ID      []byte // HMAC key for deterministic record IDs
	Grp     []byte // HMAC key for opaque session groups
}

// Subkeys derives the record keys from an AMK.
func Subkeys(amk AMK, version int) Keys {
	return Keys{
		Version: version,
		Enc:     Derive(amk[:], infoEnc, KeySize),
		ID:      Derive(amk[:], infoID, KeySize),
		Grp:     Derive(amk[:], infoGrp, KeySize),
	}
}
