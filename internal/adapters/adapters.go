// Package adapters is the one list of the adapters histori ships. Every
// place that names harnesses (the CLI, settings, init, completion, the
// browse picker, help and schema text) takes them from here, so a new
// adapter is added in one line.
package adapters

import (
	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/claudecode"
	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/adapter/opencode"
	"github.com/banjo/histori/internal/adapter/pi"
)

// entry is one shipped adapter: its constructor and its display name.
type entry struct {
	name, label string
	new         func() adapter.Adapter
}

// registry is in display order. The adapter name is also the harness
// string (model.Harness), the config section and the tool-policy key.
var registry = []entry{
	{"hermes", "Hermes Agent", func() adapter.Adapter { return hermes.New() }},
	{"opencode", "opencode", func() adapter.Adapter { return opencode.New() }},
	{"claudecode", "Claude Code", func() adapter.Adapter { return claudecode.New() }},
	{"pi", "pi", func() adapter.Adapter { return pi.New() }},
}

// All returns fresh adapters with default config, in display order.
func All() []adapter.Adapter {
	out := make([]adapter.Adapter, len(registry))
	for i, e := range registry {
		out[i] = e.new()
	}
	return out
}

// Names returns the adapter (and harness) names in display order.
func Names() []string {
	out := make([]string, len(registry))
	for i, e := range registry {
		out[i] = e.name
	}
	return out
}

// Label is the display name of an adapter, e.g. "Hermes Agent"; an
// unknown name is returned as is.
func Label(name string) string {
	for _, e := range registry {
		if e.name == name {
			return e.label
		}
	}
	return name
}
