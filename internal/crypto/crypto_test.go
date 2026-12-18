package crypto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/record"
)

func TestSealOpen(t *testing.T) {
	amk, _ := NewAMK()
	k := Subkeys(amk, 1)
	aad := RecordAAD("id1", "host1", 1)
	n, ct, err := Seal(k.Enc, []byte("hello canary"), aad)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("canary")) {
		t.Fatal("plaintext visible")
	}
	pt, err := Open(k.Enc, n, ct, aad)
	if err != nil || string(pt) != "hello canary" {
		t.Fatal(pt, err)
	}
	n2, _, _ := Seal(k.Enc, []byte("hello canary"), aad)
	if bytes.Equal(n, n2) {
		t.Fatal("nonce reused")
	}
	other, _ := NewAMK()
	if _, err := Open(Subkeys(other, 1).Enc, n, ct, aad); !errors.Is(err, ErrOpen) {
		t.Fatal("wrong key opened")
	}
	if bytes.Equal(k.Enc, k.ID) || bytes.Equal(k.ID, k.Grp) {
		t.Fatal("subkeys not independent")
	}
}

func TestAADTamperFails(t *testing.T) {
	amk, _ := NewAMK()
	k := Subkeys(amk, 1)
	n, ct, _ := Seal(k.Enc, []byte("x"), RecordAAD("id1", "host1", 1))
	for _, aad := range [][]byte{RecordAAD("id2", "host1", 1), RecordAAD("id1", "host2", 1), RecordAAD("id1", "host1", 2)} {
		if _, err := Open(k.Enc, n, ct, aad); !errors.Is(err, ErrOpen) {
			t.Fatalf("opened with aad %q", aad)
		}
	}
	ct[0] ^= 1
	if _, err := Open(k.Enc, n, ct, RecordAAD("id1", "host1", 1)); !errors.Is(err, ErrOpen) {
		t.Fatal("tampered ciphertext opened")
	}
}

func TestMnemonicRoundTrip(t *testing.T) {
	for i := 0; i < 50; i++ {
		amk, _ := NewAMK()
		m := Mnemonic(amk)
		if len(strings.Fields(m)) != 24 {
			t.Fatal(m)
		}
		got, err := ParseMnemonic("  " + strings.ToUpper(m) + "\n")
		if err != nil || got != amk {
			t.Fatalf("round trip: %v", err)
		}
	}
	// BIP39 test vector: 32 bytes of 0x00.
	var zero AMK
	want := strings.TrimSpace(strings.Repeat("abandon ", 23) + "art")
	if Mnemonic(zero) != want {
		t.Fatalf("vector: %s", Mnemonic(zero))
	}
	// 0x7f… vector from the BIP39 spec.
	b, _ := hex.DecodeString("7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f")
	k, _ := AMKFromBytes(b)
	if Mnemonic(k) != "legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth title" {
		t.Fatalf("vector 7f: %s", Mnemonic(k))
	}
	amk, _ := NewAMK()
	w := strings.Fields(Mnemonic(amk))
	w[3], w[4] = w[4], w[3]
	if w[3] != w[4] {
		if _, err := ParseMnemonic(strings.Join(w, " ")); !errors.Is(err, ErrMnemonic) {
			t.Fatal("swapped words accepted")
		}
	}
	if _, err := ParseMnemonic("abandon abandon"); !errors.Is(err, ErrMnemonic) {
		t.Fatal("short accepted")
	}
	if _, err := ParseMnemonic(strings.Repeat("notaword ", 24)); !errors.Is(err, ErrMnemonic) {
		t.Fatal("bad word accepted")
	}
	sum := sha256.Sum256([]byte(wordlistRaw))
	if hex.EncodeToString(sum[:]) != "2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda" {
		t.Fatal("wordlist corrupted")
	}
}

func TestDeterministicID(t *testing.T) {
	amk, _ := NewAMK()
	a, b := Subkeys(amk, 1), Subkeys(amk, 1)
	id1 := record.ID(a.ID, record.KindReplace, "u", "h", 1, 1)
	if id1 != record.ID(b.ID, record.KindReplace, "u", "h", 1, 1) {
		t.Fatal("ids differ across derivations")
	}
	if record.Group(a.Grp, "u") != record.Group(b.Grp, "u") || record.Group(a.Grp, "u") == record.Group(a.Grp, "v") {
		t.Fatal("group not deterministic")
	}
	other, _ := NewAMK()
	if record.ID(Subkeys(other, 1).ID, record.KindReplace, "u", "h", 1, 1) == id1 {
		t.Fatal("id independent of key")
	}
}

func TestKeyCheck(t *testing.T) {
	amk, _ := NewAMK()
	k := Subkeys(amk, 1)
	n, ct, err := KeyCheck(k)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyKeyCheck(k, n, ct); err != nil {
		t.Fatal(err)
	}
	other, _ := NewAMK()
	if err := VerifyKeyCheck(Subkeys(other, 1), n, ct); !errors.Is(err, ErrKeyMismatch) {
		t.Fatal("wrong key verified")
	}
	if err := VerifyKeyCheck(Subkeys(amk, 2), n, ct); !errors.Is(err, ErrKeyMismatch) {
		t.Fatal("wrong version verified")
	}
}

func TestPairing(t *testing.T) {
	p, _ := NewPairing()
	code := p.Code()
	if len(strings.ReplaceAll(code, "-", "")) != 26 {
		t.Fatal(code)
	}
	q, err := ParsePairing(strings.ToLower(strings.ReplaceAll(code, "-", " ")))
	if err != nil || q.ID() != p.ID() {
		t.Fatal(err)
	}
	amk, _ := NewAMK()
	n, ct, _ := p.Wrap(amk, 3)
	got, v, err := q.Unwrap(n, ct)
	if err != nil || got != amk || v != 3 {
		t.Fatal(err)
	}
	r, _ := NewPairing()
	if _, _, err := r.Unwrap(n, ct); err == nil {
		t.Fatal("other code unwrapped")
	}
	if bytes.Contains(ct, amk[:]) {
		t.Fatal("amk visible")
	}
	if _, err := ParsePairing("ABCD"); err == nil {
		t.Fatal("short code accepted")
	}
}
