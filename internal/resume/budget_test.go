package resume_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/model"
	. "github.com/banjo/histori/internal/resume"
)

// bigSession ingests one generated 60-turn Hermes session.
func bigSession(t *testing.T) (*index.Index, string) {
	t.Helper()
	ctx := context.Background()
	home := filepath.Join(t.TempDir(), ".hermes")
	db, err := hermestest.Create(filepath.Join(home, "state.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hermestest.Generate(db, hermestest.Synthetic{Sessions: 1, TurnsPerSession: 60, Seed: 7}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	t.Setenv("HERMES_HOME", home)
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	eng := &ingest.Engine{Index: idx, Adapters: []adapter.Adapter{hermes.New()}, Host: testHost}
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	return idx, model.SessionUID(model.HarnessHermes, testHost.ID, "default", "20261201_000000_syn00000")
}

func userTurns(tr Transcript) int {
	n := 0
	for _, tu := range tr.Turns {
		if tu.Role == User {
			n++
		}
	}
	return n
}

func TestBudget(t *testing.T) {
	ctx := context.Background()
	idx, uid := bigSession(t)
	all, err := Prepare(ctx, idx, uid, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if userTurns(all) != 60 || all.Omitted != 0 || all.EstTokens <= 60000 {
		t.Fatalf("unbudgeted: %d user turns, omitted %d, ~%d tokens", userTurns(all), all.Omitted, all.EstTokens)
	}
	last := all.Turns[len(all.Turns)-1]

	fit, err := Prepare(ctx, idx, uid, Options{MaxTokens: 60000})
	if err != nil {
		t.Fatal(err)
	}
	if fit.EstTokens > 60000 || fit.Omitted == 0 || fit.Turns[0].Role != User {
		t.Fatalf("budgeted: ~%d tokens, omitted %d, first %s", fit.EstTokens, fit.Omitted, fit.Turns[0].Role)
	}
	if fit.Turns[len(fit.Turns)-1].Text != last.Text {
		t.Fatal("the last turn was dropped")
	}
	if fit.Omitted+len(fit.Turns) != len(all.Turns) {
		t.Fatalf("omitted %d + kept %d != %d", fit.Omitted, len(fit.Turns), len(all.Turns))
	}
	if want := "earlier messages were omitted to fit the budget"; !strings.Contains(fit.Preamble, want) {
		t.Fatalf("preamble: %s", fit.Preamble)
	}

	three, _ := Prepare(ctx, idx, uid, Options{Last: 3})
	if userTurns(three) != 3 || three.Turns[0].Role != User || three.Omitted == 0 {
		t.Fatalf("--last 3: %d user turns", userTurns(three))
	}
	// --last applies first, then the budget.
	both, _ := Prepare(ctx, idx, uid, Options{Last: 3, MaxTokens: 60000})
	if userTurns(both) != 3 {
		t.Fatalf("--last 3 --max-tokens: %d user turns", userTurns(both))
	}
	// A budget smaller than the last turn keeps the last turn.
	tiny, _ := Prepare(ctx, idx, uid, Options{MaxTokens: 10})
	if userTurns(tiny) != 1 || tiny.Turns[len(tiny.Turns)-1].Text != last.Text {
		t.Fatalf("tiny budget: %d user turns", userTurns(tiny))
	}
}

func TestBudgetSmallSessionUnchanged(t *testing.T) {
	idx := fixtureIndex(t)
	uid := model.SessionUID(model.HarnessHermes, testHost.ID, "default", "20261218_100000_disc0001")
	a, _ := Prepare(context.Background(), idx, uid, Options{})
	b, _ := Prepare(context.Background(), idx, uid, Options{MaxTokens: 60000, Last: 50})
	if len(a.Turns) != len(b.Turns) || b.Omitted != 0 || a.Preamble != b.Preamble {
		t.Fatalf("small session changed: %d vs %d turns, omitted %d", len(a.Turns), len(b.Turns), b.Omitted)
	}
}
