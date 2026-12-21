package adapters

import (
	"slices"
	"testing"
)

// TestRegistry: every adapter's name is its harness string (the tool
// policy and the config section are looked up by it), names are unique,
// and every adapter has a label.
func TestRegistry(t *testing.T) {
	all := All()
	names := Names()
	if len(all) != len(names) || len(all) == 0 {
		t.Fatalf("All %d, Names %d", len(all), len(names))
	}
	for i, a := range all {
		if a.Name() != names[i] {
			t.Errorf("All()[%d] = %s, Names()[%d] = %s", i, a.Name(), i, names[i])
		}
		if string(a.Harness()) != a.Name() {
			t.Errorf("%s: harness %q differs from the adapter name", a.Name(), a.Harness())
		}
		if Label(a.Name()) == "" {
			t.Errorf("%s: no label", a.Name())
		}
		if slices.Index(names, a.Name()) != i {
			t.Errorf("%s listed twice", a.Name())
		}
	}
	if All()[0] == all[0] {
		t.Error("All returns shared adapters; each call must be fresh")
	}
	if Label("nope") != "nope" {
		t.Error("unknown label")
	}
}
