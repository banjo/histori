package tui

import (
	"context"

	"github.com/banjo/histori/internal/status"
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
