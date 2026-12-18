package hermes

import (
	"testing"

	"github.com/banjo/histori/internal/model"
)

func TestLineage(t *testing.T) {
	a, src, _ := setup(t)
	cases := []struct {
		id, parent string
		kind       model.RelationKind
		platform   string
	}{
		{"20261218_102500_subag001", "20261218_100000_disc0001", model.RelSubagent, "discord"},
		{"20261218_105000_subag002", "20261218_102500_subag001", model.RelSubagent, "discord"},
		{"20261218_103100_comp0002", "20261218_103000_comp0001", model.RelContinuation, "discord"},
		{"20261218_103500_fork0001", "20261218_100500_tele0001", model.RelFork, "telegram"},
		{"20261218_101500_cli00001", "", "", "cli"},
	}
	for _, c := range cases {
		d := readAll(t, a, src, c.id, "")
		s := d.Session
		if s.Platform != c.platform {
			t.Errorf("%s platform = %q, want %q", c.id, s.Platform, c.platform)
		}
		if c.parent == "" {
			if s.Parent != nil {
				t.Errorf("%s has parent %+v", c.id, s.Parent)
			}
			continue
		}
		if s.Parent == nil || s.Parent.UID != src.UID(c.parent) || s.Parent.Kind != c.kind {
			t.Errorf("%s parent = %+v, want %s %s", c.id, s.Parent, c.parent, c.kind)
		}
	}
	d := readAll(t, a, src, "20261218_105000_subag002", "")
	if d.Session.Meta["lineage_root"] != "20261218_100000_disc0001" || d.Session.Meta["lineage_depth"] != "2" {
		t.Fatalf("meta = %v", d.Session.Meta)
	}
}
