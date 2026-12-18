package model

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNormalizeTag(t *testing.T) {
	ok := map[string]string{"jobb": "jobb", " Jobb ": "jobb", "HEMMA-dator_2": "hemma-dator_2", "Göteborg": "göteborg",
		"日本": "日本", strings.Repeat("ä", 32): strings.Repeat("ä", 32)}
	for in, want := range ok {
		got, err := NormalizeTag(in)
		if err != nil || got != want {
			t.Errorf("NormalizeTag(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "  ", "a b", "a,b", "a.b", "#jobb", "a/b", strings.Repeat("x", 33), "emoji😀"} {
		if got, err := NormalizeTag(bad); err == nil {
			t.Errorf("NormalizeTag(%q) = %q, want error", bad, got)
		}
	}
}

func TestNormalizeTags(t *testing.T) {
	got, err := NormalizeTags([]string{"b", "A", "a", "c", "B"})
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("%v %v", got, err)
	}
	var many []string
	for i := range MaxTags + 1 {
		many = append(many, "t"+strings.Repeat("x", i))
	}
	if _, err := NormalizeTags(many); err == nil {
		t.Fatal("17 tags accepted")
	}
	if got := CleanTags(append(many, "bad tag", "")); len(got) != MaxTags {
		t.Fatalf("CleanTags kept %d", len(got))
	}
}

func TestMetaHashTags(t *testing.T) {
	s := Session{UID: "u", StartedAt: time.Unix(1, 0)}
	h := MetaHash(s)
	s.Tags = []string{}
	if MetaHash(s) != h {
		t.Fatal("empty tags changed the hash")
	}
	s.Tags = []string{"jobb"}
	if MetaHash(s) == h {
		t.Fatal("tags do not change the hash")
	}
	tagged := MetaHash(s)
	s.TagsUpdatedAt = time.Unix(5, 123456789)
	a := MetaHash(s)
	s.TagsUpdatedAt = time.Unix(5, 123456000).In(time.FixedZone("x", 3600))
	if a == tagged || MetaHash(s) != a {
		t.Fatal("tags time not hashed at µs precision in UTC")
	}
}

func TestNewerTags(t *testing.T) {
	t1, t2 := time.Unix(10, 0), time.Unix(20, 0)
	if !NewerTags([]string{"a"}, t2, []string{"b"}, t1) || NewerTags([]string{"b"}, t1, []string{"a"}, t2) {
		t.Fatal("later timestamp must win")
	}
	if NewerTags(nil, time.Time{}, []string{"a"}, t1) {
		t.Fatal("unstamped tags must lose")
	}
	x, y := []string{"a"}, []string{"b"}
	if NewerTags(x, t1, y, t1) == NewerTags(y, t1, x, t1) {
		t.Fatal("tie must be decided the same way on both sides")
	}
}
