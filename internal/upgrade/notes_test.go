package upgrade

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/upgrade/upgradetest"
)

func TestBreakingSection(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"### Breaking\n\n- a\n- b\n\n### Features\n\n- c\n", "- a\n- b"},
		{"## Breaking\nmigrate:\n### details\nrun x\n## Other\n- y", "migrate:\n### details\nrun x"},
		{"### Features\n- c\n", ""},
		{"#### Breaking\n- deep\n", ""},
		{"### breaking:\r\n- lower\r\n", "- lower"},
		{"### Breaking\n- last", "- last"},
	} {
		if got := BreakingSection(tc.body); got != tc.want {
			t.Errorf("BreakingSection(%q) = %q, want %q", tc.body, got, tc.want)
		}
	}
}

func TestNotes(t *testing.T) {
	s := upgradetest.New(t)
	s.Add(upgradetest.Release{Tag: "v0.1.1", Body: "### Breaking\n- too old\n"})
	s.Add(upgradetest.Release{Tag: "v0.1.2", Body: "### Breaking\n\n- **cfg:** renamed [x] to [y]\n\n### Features\n- z\n"})
	s.Add(upgradetest.Release{Tag: "v0.1.3", Body: "### Fixes\n- q\n"})
	s.Add(upgradetest.Release{Tag: "v0.1.4", Body: "## Breaking\n- draft\n", Draft: true})
	s.Add(upgradetest.Release{Tag: "v0.1.5", Body: "## Breaking\n- after target\n"})
	notes, err := src(s).Notes(context.Background(), Version{0, 1, 1}, Version{0, 1, 4})
	if err != nil {
		t.Fatal(err)
	}
	want := []Note{{Version: "v0.1.2", Text: "- **cfg:** renamed [x] to [y]"}}
	if !reflect.DeepEqual(notes, want) {
		t.Errorf("notes = %+v", notes)
	}
	if got := s.Requests(); len(got) != 1 || got[0] != "GET /repos/banjo/histori/releases?per_page=100" {
		t.Errorf("requests %v", got)
	}

	// Oldest first.
	s.Add(upgradetest.Release{Tag: "v0.1.3", Body: "### Breaking\n- second\n"})
	notes, _ = src(s).Notes(context.Background(), Version{0, 1, 1}, Version{0, 1, 3})
	if len(notes) != 2 || notes[0].Version != "v0.1.2" || notes[1].Version != "v0.1.3" {
		t.Errorf("notes = %+v", notes)
	}

	// A downgrade or the same version asks nothing.
	s.Reset()
	if notes, err := src(s).Notes(context.Background(), Version{0, 1, 3}, Version{0, 1, 3}); notes != nil || err != nil || len(s.Requests()) != 0 {
		t.Errorf("same version: %v %v %v", notes, err, s.Requests())
	}
}

func TestNotesRateLimited(t *testing.T) {
	s := upgradetest.New(t)
	s.NotesStatus = http.StatusForbidden
	_, err := src(s).Notes(context.Background(), Version{0, 1, 1}, Version{0, 1, 2})
	if err == nil || err.Error() != "GitHub API rate limit reached" {
		t.Fatalf("err = %v", err)
	}
	s.NotesStatus = http.StatusInternalServerError
	_, err = src(s).Notes(context.Background(), Version{0, 1, 1}, Version{0, 1, 2})
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v", err)
	}
}
