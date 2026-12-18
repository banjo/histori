package crypto

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// The BIP39 English wordlist (bitcoin/bips bip-0039/english.txt,
// sha256 2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda).
//
//go:embed bip39_english.txt
var wordlistRaw string

var (
	wordsOnce sync.Once
	words     []string
	wordIndex map[string]int
)

func wordlist() ([]string, map[string]int) {
	wordsOnce.Do(func() {
		words = strings.Fields(wordlistRaw)
		wordIndex = make(map[string]int, len(words))
		for i, w := range words {
			wordIndex[w] = i
		}
	})
	return words, wordIndex
}

// Mnemonic encodes the AMK as a 24-word BIP39 mnemonic (256 bits of
// entropy plus an 8-bit SHA-256 checksum).
func Mnemonic(amk AMK) string {
	wl, _ := wordlist()
	sum := sha256.Sum256(amk[:])
	bits := append(amk[:], sum[0]) // 264 bits
	out := make([]string, 24)
	for i := range out {
		idx := 0
		for j := 0; j < 11; j++ {
			bit := i*11 + j
			idx = idx<<1 | int(bits[bit/8]>>(7-bit%8)&1)
		}
		out[i] = wl[idx]
	}
	return strings.Join(out, " ")
}

// ErrMnemonic is returned for a malformed recovery key.
var ErrMnemonic = errors.New("recovery key must be 24 BIP39 words")

// ParseMnemonic decodes a 24-word recovery key and verifies its checksum.
// Case and extra whitespace are ignored.
func ParseMnemonic(s string) (AMK, error) {
	var k AMK
	_, idx := wordlist()
	f := strings.Fields(strings.ToLower(s))
	if len(f) != 24 {
		return k, fmt.Errorf("%w (got %d)", ErrMnemonic, len(f))
	}
	var bits [33]byte
	for i, w := range f {
		n, ok := idx[w]
		if !ok {
			return k, fmt.Errorf("%w: %q is not a BIP39 word", ErrMnemonic, w)
		}
		for j := 0; j < 11; j++ {
			if n>>(10-j)&1 == 1 {
				bit := i*11 + j
				bits[bit/8] |= 1 << (7 - bit%8)
			}
		}
	}
	copy(k[:], bits[:32])
	sum := sha256.Sum256(k[:])
	if sum[0] != bits[32] {
		return AMK{}, fmt.Errorf("%w: checksum mismatch (a word is wrong or out of order)", ErrMnemonic)
	}
	return k, nil
}
