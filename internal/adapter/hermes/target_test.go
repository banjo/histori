package hermes

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/adaptertest"
	"github.com/banjo/histori/internal/model"
)

func TestTargetProbe(t *testing.T) {
	bin := adaptertest.Sandbox(t)
	r := &adaptertest.Runner{}
	if _, err := New().Probe(context.Background(), r, ""); !errors.Is(err, adapter.ErrNoBinary) {
		t.Fatalf("missing: %v", err)
	}
	p := adaptertest.Bin(t, bin, "hermes")
	r.Fn = func(adapter.Command) (string, string, error) { return "Hermes Agent v0.9\n", "", nil }
	info, err := New().Probe(context.Background(), r, "")
	if err != nil || info.Path != p || info.Name != "hermes" || info.Version != "Hermes Agent v0.9" || info.Layout != "" {
		t.Fatalf("%+v %v", info, err)
	}
}

func TestTargetLaunchNative(t *testing.T) {
	info := adapter.TargetInfo{Path: "/usr/bin/hermes", Name: "hermes"}
	a := New()
	c, err := a.LaunchNative(info, model.Session{NativeID: "20261218_100000_disc0001", Profile: model.DefaultProfile},
		adapter.LaunchOptions{Dir: "/root"})
	if err != nil || c.String() != "hermes --resume 20261218_100000_disc0001" || c.Dir != "/root" || len(c.Env) != 0 {
		t.Fatalf("default: %q %+v %v", c.String(), c, err)
	}
	a.cfg.Home = "/srv/hermes"
	c, _ = a.LaunchNative(info, model.Session{NativeID: "20261218_x", Profile: "work"}, adapter.LaunchOptions{})
	if c.String() != "hermes -p work --resume 20261218_x" || !slices.Equal(c.Env, []string{"HERMES_HOME=/srv/hermes"}) {
		t.Fatalf("work: %q %+v", c.String(), c)
	}
}
