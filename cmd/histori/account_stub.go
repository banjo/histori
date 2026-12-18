package main

import (
	"context"

	"github.com/banjo/histori/internal/ingest"
)

// accountIDKey returns the record ID key derived from the account master
// key, once `histori setup` has run. Replaced in Phase 2.
func (a *app) accountIDKey(context.Context) ([]byte, bool, error) { return nil, false, nil }

// attachSync wires push/pull and the server's SSE nudge into a watcher
// once sync is set up. Replaced in Phase 2.
func (a *app) attachSync(context.Context, *ingest.Watcher) error { return nil }
