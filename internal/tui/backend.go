package tui

import (
	"context"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/transcript"
)

// Service actions a view can ask for.
const (
	ServiceInstall   = "install"
	ServiceUninstall = "uninstall"
	ServiceStart     = "start"
	ServiceStop      = "stop"
	ServiceRestart   = "restart"
)

// StatusBackend is what the status dashboard needs.
type StatusBackend interface {
	// Status collects the report (offline: no device fetch).
	Status(ctx context.Context, offline bool) status.Report
	// Sync runs one ingest + sync round and summarizes it.
	Sync(ctx context.Context) (string, error)
	// ServiceAction runs a background service action and summarizes it.
	ServiceAction(ctx context.Context, action string) (string, error)
}

// BrowseBackend is what the session browser needs.
type BrowseBackend interface {
	// List returns recent sessions (the empty query).
	List(ctx context.Context, f index.Filter) ([]index.SessionInfo, error)
	// Search runs a full-text search, best hit per session.
	Search(ctx context.Context, q string, f index.Filter) ([]index.Hit, error)
	// Transcript loads a session with messages[offset:offset+limit]
	// (limit 0: all).
	Transcript(ctx context.Context, uid string, offset, limit int) (transcript.Transcript, error)
}
