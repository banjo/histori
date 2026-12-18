package crypto

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

// PairingSecretSize is the entropy of a pairing code (128 bits): enough
// that no PAKE is needed, since the code is never guessable online within
// its 10 minute, 5-attempt life.
const PairingSecretSize = 16

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// Pairing is a one-time pairing secret.
type Pairing struct {
	secret []byte
}

// NewPairing generates a fresh pairing secret.
func NewPairing() (Pairing, error) {
	s := make([]byte, PairingSecretSize)
	if _, err := io.ReadFull(rand.Reader, s); err != nil {
		return Pairing{}, err
	}
	return Pairing{secret: s}, nil
}

// Code renders the secret as 26 base32 characters in groups of four,
// e.g. ABCD-EFGH-…-XY.
func (p Pairing) Code() string {
	s := b32.EncodeToString(p.secret)
	var parts []string
	for len(s) > 4 {
		parts = append(parts, s[:4])
		s = s[4:]
	}
	return strings.Join(append(parts, s), "-")
}

// ErrPairingCode is returned for a malformed pairing code.
var ErrPairingCode = errors.New("pairing code must be 26 letters/digits, e.g. ABCD-EFGH-…")

// ParsePairing reads a code typed by a human (dashes, spaces and case are
// ignored).
func ParsePairing(code string) (Pairing, error) {
	c := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	b, err := b32.DecodeString(c)
	if err != nil || len(b) != PairingSecretSize {
		return Pairing{}, ErrPairingCode
	}
	return Pairing{secret: b}, nil
}

// ID is the pairing's public identifier: HKDF(secret, "id"). The server
// stores the wrapped key under it.
func (p Pairing) ID() string {
	return hex.EncodeToString(Derive(p.secret, "histori/v1/pairing-id", 16))
}

func (p Pairing) wrapKey() []byte { return Derive(p.secret, "histori/v1/pairing-wrap", KeySize) }

// Wrap seals AMK‖key_version under the pairing's wrap key.
func (p Pairing) Wrap(amk AMK, version int) (nonce, ct []byte, err error) {
	pt := make([]byte, KeySize+4)
	copy(pt, amk[:])
	binary.BigEndian.PutUint32(pt[KeySize:], uint32(version))
	return Seal(p.wrapKey(), pt, []byte("pairing\x00"+p.ID()))
}

// Unwrap opens a wrapped AMK.
func (p Pairing) Unwrap(nonce, ct []byte) (AMK, int, error) {
	pt, err := Open(p.wrapKey(), nonce, ct, []byte("pairing\x00"+p.ID()))
	if err != nil || len(pt) != KeySize+4 {
		return AMK{}, 0, ErrOpen
	}
	amk, _ := AMKFromBytes(pt[:KeySize])
	return amk, int(binary.BigEndian.Uint32(pt[KeySize:])), nil
}
