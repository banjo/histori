package record

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
)

func TestEncodeDecode(t *testing.T) {
	s := model.Session{UID: "a/b/c/d", Title: "t"}
	p := Payload{Kind: KindReplace, SessionUID: s.UID, Session: &s, Messages: []model.Message{{UID: "m", Text: "hello"}}, Part: 1, Parts: 1}
	b, err := Encode(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.Title != "t" || got.Messages[0].Text != "hello" || got.Op() != OpReplace {
		t.Fatalf("%+v", got)
	}
}

func TestIDDeterministic(t *testing.T) {
	a := ID([]byte("k"), KindAppend, "u", "h", 0, 0)
	if a != ID([]byte("k"), KindAppend, "u", "h", 0, 0) || len(a) != 32 {
		t.Fatal(a)
	}
	if a == ID([]byte("k2"), KindAppend, "u", "h", 0, 0) || a == ID([]byte("k"), KindReplace, "u", "h", 0, 0) {
		t.Fatal("id ignores inputs")
	}
}

func TestChunk(t *testing.T) {
	var msgs []model.Message
	for i := 0; i < 10; i++ {
		msgs = append(msgs, model.Message{UID: "m", Text: strings.Repeat("x", 300)})
	}
	parts := Chunk(msgs, 1000)
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	if len(parts) < 3 || n != 10 {
		t.Fatalf("parts=%d n=%d", len(parts), n)
	}
	if len(Chunk(nil, 0)) != 1 {
		t.Fatal("empty should give one part")
	}
}

func TestCodecs(t *testing.T) {
	s := model.Session{UID: "a/b/c/d", Title: "t"}
	p := Payload{Kind: KindAppend, SessionUID: s.UID, Session: &s, Messages: []model.Message{{UID: "m", Text: strings.Repeat("hello ", 1000)}}}
	z, _ := Encode(p)
	g, _ := EncodeV1(p)
	if z[0] != CodecZstd || g[0] != 0x1f || g[1] != 0x8b {
		t.Fatalf("markers: %x %x", z[:4], g[:2])
	}
	if len(z) >= len(g) {
		t.Errorf("zstd %d bytes, gzip %d", len(z), len(g))
	}
	for name, b := range map[string][]byte{"zstd": z, "gzip": g} {
		got, err := Decode(b)
		if err != nil || got.Messages[0].Text != p.Messages[0].Text || got.Op() != OpAppend {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, b := range map[string][]byte{"empty": nil, "unknown": []byte("{}"), "truncated zstd": z[:len(z)/2],
		"truncated gzip": g[:len(g)/2], "zstd marker only": {CodecZstd}} {
		if _, err := Decode(b); err == nil {
			t.Errorf("%s decoded", name)
		}
	}
}

// TestDecodeBombGuard: neither codec inflates past MaxDecoded.
func TestDecodeBombGuard(t *testing.T) {
	big := make([]byte, MaxDecoded+1024)
	copy(big, `{"kind":"messages.append","session_uid":"`)
	for i := 40; i < len(big); i++ {
		big[i] = 'a'
	}
	z := zenc.EncodeAll(big, []byte{CodecZstd})
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(big)
	w.Close()
	for name, b := range map[string][]byte{"zstd": z, "gzip": gz.Bytes()} {
		if len(b) > 1<<20 {
			t.Fatalf("%s bomb not small: %d", name, len(b))
		}
		if _, err := Decode(b); err == nil {
			t.Errorf("%s: %d bytes decoded", name, len(big))
		}
	}
}

// TestMetaKeysRoundTrip: the metadata keys travel in Session.Meta, which
// both codecs carry unchanged; no payload or session field was added for
// them, so an older client decodes the same record.
func TestMetaKeysRoundTrip(t *testing.T) {
	s := model.Session{UID: "a/b/c/d", Meta: map[string]string{model.MetaGitBranch: "main", model.MetaTokensIn: "12",
		model.MetaCostUSD: "0.5", model.MetaCostEstimated: "1", model.MetaHermesChatName: "Budget DM",
		model.MetaOpencodeVersion: "2.3.0", "a.future_key": "x"}}
	for name, enc := range map[string]func(Payload) ([]byte, error){"v2": Encode, "v1": EncodeV1} {
		b, err := enc(Payload{Kind: KindMeta, SessionUID: s.UID, Session: &s})
		if err != nil {
			t.Fatal(err)
		}
		got, err := Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Session.Meta) != len(s.Meta) || got.Session.Meta[model.MetaHermesChatName] != "Budget DM" ||
			got.Session.Meta["a.future_key"] != "x" || len(got.Messages) != 0 {
			t.Errorf("%s: %+v", name, got.Session.Meta)
		}
	}
}
