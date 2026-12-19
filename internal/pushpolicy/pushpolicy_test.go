package pushpolicy

import (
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
