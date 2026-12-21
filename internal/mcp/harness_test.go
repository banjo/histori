package mcp

import (
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapters"
)

// TestHarnessTextListsAdapters: the harness filter's schema text (a
// struct tag, so a constant) and the server instructions name every
// shipped adapter. Adding an adapter to the registry fails here until
// the text says so.
func TestHarnessTextListsAdapters(t *testing.T) {
	f, _ := reflect.TypeFor[Filter]().FieldByName("Harness")
	schema := f.Tag.Get("jsonschema")
	for _, n := range adapters.Names() {
		if !strings.Contains(schema, n) {
			t.Errorf("Filter.Harness schema %q does not name %s", schema, n)
		}
		if !strings.Contains(Instructions, adapters.Label(n)) {
			t.Errorf("Instructions do not name %s", adapters.Label(n))
		}
	}
}
