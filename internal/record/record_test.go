package record

import (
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
