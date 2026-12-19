package pushpolicy

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
)

func ptr(b bool) *bool { return &b }

func TestPolicyDefaultPushes(t *testing.T) {
	var p Policy
	if !p.PushDefault() || !p.IsDefault() || p.Mode() != "all" {
		t.Fatalf("zero policy: push %v default %v mode %s", p.PushDefault(), p.IsDefault(), p.Mode())
	}
	s := model.Session{UID: "u", HostID: "h"}
	if !p.Allow(s, false) {
		t.Fatal("default policy withholds a session")
	}
	if p.Allow(s, true) {
		t.Fatal("a session whose parent is withheld was allowed")
	}
}

func TestPolicyPullOnly(t *testing.T) {
	p := Policy{Push: ptr(false)}
	if p.PushDefault() || p.IsDefault() || p.Mode() != "off" {
		t.Fatalf("push = false: push %v default %v mode %s", p.PushDefault(), p.IsDefault(), p.Mode())
	}
	if p.Allow(model.Session{UID: "u"}, false) {
		t.Fatal("pull-only allowed a session")
	}
}

func TestPolicyFingerprint(t *testing.T) {
	var unset Policy
	on, off := Policy{Push: ptr(true)}, Policy{Push: ptr(false)}
	if unset.Fingerprint("h") != on.Fingerprint("h") {
		t.Fatal("unset and push = true differ")
	}
	if on.Fingerprint("h") == off.Fingerprint("h") {
		t.Fatal("push = true and false have the same fingerprint")
	}
	if on.Fingerprint("h") == on.Fingerprint("h2") {
		t.Fatal("the host ID is not part of the fingerprint")
	}
	if len(on.Fingerprint("h")) != 64 {
		t.Fatalf("fingerprint %q", on.Fingerprint("h"))
	}
}

func validated(t *testing.T, p Policy) Policy {
	t.Helper()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRuleMatch: first match wins, conditions AND, lists OR, paths on
// whole components with ~ expanded, parent-withheld overrides.
func TestRuleMatch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := validated(t, Policy{Push: ptr(true), Rules: []Rule{
		{Push: ptr(false), Tags: []string{"JOBB", "client-x"}},
		{Push: ptr(false), Paths: []string{"~/work", "/srv/acme/"}},
		{Push: ptr(true), Harness: []string{"Hermes"}, Platform: []string{"discord", "telegram"}},
		{Push: ptr(false), Harness: []string{"hermes"}},
		{Push: ptr(true), Profile: []string{"madde"}, Paths: []string{"/a/b"}},
		{Push: ptr(false), Paths: []string{"/a"}},
	}})
	if !slices.Equal(p.Rules[0].Tags, []string{"client-x", "jobb"}) || p.Rules[1].Paths[0] != filepath.Join(home, "work") || p.Rules[1].Paths[1] != "/srv/acme" {
		t.Fatalf("not normalized: %+v", p.Rules[:2])
	}
	oc := func(cwd string) model.Session {
		return model.Session{Harness: model.HarnessOpencode, Platform: "cli", Profile: "default", Cwd: cwd}
	}
	for _, c := range []struct {
		name   string
		s      model.Session
		parent bool
		want   bool
	}{
		{"no rule matches: default", oc("/home/x/private"), false, true},
		{"tag, any of the list", model.Session{Harness: model.HarnessOpencode, Tags: []string{"other", "client-x"}}, false, false},
		{"path below ~/work", oc(filepath.Join(home, "work", "repo")), false, false},
		{"path equal", oc("/srv/acme"), false, false},
		{"path prefix is not a component", oc("/srv/acmeco"), false, true},
		{"git_repo under a path", model.Session{Harness: model.HarnessOpencode, GitRepo: "/srv/acme/x"}, false, false},
		{"relative cwd never matches", oc("srv/acme"), false, true},
		{"AND: hermes on discord", model.Session{Harness: model.HarnessHermes, Platform: "discord"}, false, true},
		{"AND fails, next rule: hermes on slack", model.Session{Harness: model.HarnessHermes, Platform: "slack"}, false, false},
		{"first match wins over a later deny", model.Session{Harness: model.HarnessOpencode, Profile: "madde", Cwd: "/a/b/c"}, false, true},
		{"profile AND path fails", model.Session{Harness: model.HarnessOpencode, Profile: "other", Cwd: "/a/b/c"}, false, false},
		{"parent withheld overrides an allow rule", model.Session{Harness: model.HarnessHermes, Platform: "discord"}, true, false},
	} {
		if got := p.Allow(c.s, c.parent); got != c.want {
			t.Errorf("%s: Allow = %v, want %v", c.name, got, c.want)
		}
	}
	if p.Mode() != "rules" || p.RuleCount() != 6 || p.IsDefault() {
		t.Fatalf("mode %s rules %d default %v", p.Mode(), p.RuleCount(), p.IsDefault())
	}
	// Pull-only plus an allow-list.
	allow := validated(t, Policy{Push: ptr(false), Rules: []Rule{{Push: ptr(true), Harness: []string{"hermes"}}}})
	if allow.Allow(oc("/x"), false) || !allow.Allow(model.Session{Harness: model.HarnessHermes}, false) {
		t.Fatal("allow-list")
	}
}

func TestRuleValidate(t *testing.T) {
	for _, c := range []struct {
		r    Rule
		want string
	}{
		{Rule{Tags: []string{"jobb"}}, "#2: push = true or false is required"},
		{Rule{Push: ptr(false)}, "#2: no conditions"},
		{Rule{Push: ptr(false), Tags: []string{"BAD!"}}, "#2: tags:"},
		{Rule{Push: ptr(false), Paths: []string{"relative/dir"}}, "#2: paths:"},
		{Rule{Push: ptr(false), Harness: []string{""}}, "#2: empty value"},
	} {
		p := Policy{Rules: []Rule{{Push: ptr(true), Harness: []string{"hermes"}}, c.r}}
		err := p.Validate()
		if err == nil || !strings.Contains(err.Error(), "[[sync.rules]] "+c.want) {
			t.Errorf("%+v: %v, want %q", c.r, err, c.want)
		}
	}
}

func TestRuleFingerprint(t *testing.T) {
	a := validated(t, Policy{Rules: []Rule{{Push: ptr(false), Tags: []string{"jobb"}}}})
	b := validated(t, Policy{Rules: []Rule{{Push: ptr(false), Tags: []string{"JOBB"}}}})
	c := validated(t, Policy{Rules: []Rule{{Push: ptr(true), Tags: []string{"jobb"}}}})
	if a.Fingerprint("h") != b.Fingerprint("h") || a.Fingerprint("h") == c.Fingerprint("h") ||
		a.Fingerprint("h") == (Policy{}).Fingerprint("h") {
		t.Fatal("fingerprints do not follow the rules")
	}
}
