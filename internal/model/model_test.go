package model

import (
	"testing"
	"time"
)

func TestUIDRoundTrip(t *testing.T) {
	cases := []struct {
		h                  Harness
		host, prof, native string
		want               string
	}{
		{HarnessHermes, "h1", "", "20261218_164033_fb55f6c9", "hermes/h1/default/20261218_164033_fb55f6c9"},
		{HarnessOpencode, "h2", "work", "ses_a/b", "opencode/h2/work/ses_a/b"},
	}
	for _, c := range cases {
		uid := SessionUID(c.h, c.host, c.prof, c.native)
		if uid != c.want {
			t.Fatalf("uid = %q, want %q", uid, c.want)
		}
		p, err := ParseUID(uid)
		if err != nil {
			t.Fatal(err)
		}
		prof := c.prof
		if prof == "" {
			prof = DefaultProfile
		}
		if p.Harness != c.h || p.HostID != c.host || p.Profile != prof || p.NativeID != c.native {
			t.Fatalf("parse %q = %+v", uid, p)
		}
	}
	for _, bad := range []string{"", "a/b/c", "a//c/d"} {
		if _, err := ParseUID(bad); err == nil {
			t.Fatalf("ParseUID(%q) succeeded", bad)
		}
	}
}

func TestHashStable(t *testing.T) {
	ts := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	s := Session{UID: "x", StartedAt: ts, Meta: map[string]string{}}
	m := []Message{{UID: "m1", Text: "hi", Time: ts}}
	a := Hash(s, m)
	s.Meta = nil
	s.SourceDeleted = true
	s.StartedAt = ts.In(time.FixedZone("x", 3600))
	if b := Hash(s, m); a != b {
		t.Fatal("hash depends on non-content fields")
	}
	m[0].Text = "ho"
	if Hash(s, m) == a {
		t.Fatal("hash ignores content")
	}
}

func TestUnixFloat(t *testing.T) {
	got := UnixFloat(1766052033.123456)
	if got.UnixMicro() != 1766052033123456 {
		t.Fatalf("got %v", got.UnixMicro())
	}
}
