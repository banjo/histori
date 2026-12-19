package tui

import (
	"context"

	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/settings"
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
	// TagCounts counts sessions per tag (Host: this machine's).
	TagCounts(ctx context.Context) ([]index.TagCount, error)
	// Hosts and Platforms are the distinct values in the index.
	Hosts(ctx context.Context) ([]string, error)
	Platforms(ctx context.Context) ([]string, error)
	// EditTags adds and removes (normalized) tags on one session, as
	// `tag add/rm` does (sync push included), and returns the session's
	// tags afterwards and a note (e.g. "queued for the next sync").
	EditTags(ctx context.Context, uid string, add, remove []string) (tags []string, note string, err error)
}

// TagsBackend is what the tags view needs.
type TagsBackend interface {
	TagCounts(ctx context.Context) ([]index.TagCount, error)
}

// DevicesBackend is what the devices view needs.
type DevicesBackend interface {
	// Devices lists the account's machines; signedIn is false (and the
	// list empty) when this machine has no account.
	Devices(ctx context.Context) (list []status.Device, signedIn bool, err error)
}

// SettingRow is one setting with its effective value.
type SettingRow struct {
	Setting settings.Setting
	Value   any
	// Source is "env:<VAR>", "file", "built-in" or "default".
	Source string
	// ReadOnly, when set, says why the editor cannot change it.
	ReadOnly string
}

// Followup is something to offer after settings were saved.
type Followup struct {
	Kind string
	// Question is what the user answers with y or n.
	Question string
	// Add and Remove carry a host tag change.
	Add, Remove []string
}

// SettingsBackend is what the settings editor needs.
type SettingsBackend interface {
	// Settings returns the rows to show and the config file as read, the
	// base of the edit.
	Settings(ctx context.Context) ([]SettingRow, config.Edit, error)
	// Preview applies changes to base without writing (validated as
	// `config set` validates).
	Preview(base config.Edit, changes []config.Change) (config.Edit, error)
	// Save writes the changes if the file still holds base (else an
	// error wrapping config.ErrChanged) and returns the follow-ups.
	Save(ctx context.Context, base config.Edit, changes []config.Change) ([]Followup, error)
	// RunFollowup does a follow-up the user said yes to.
	RunFollowup(ctx context.Context, f Followup) (string, error)
	// ServiceActions lists the background service actions possible on
	// this system, or a note saying why there are none.
	ServiceActions(ctx context.Context) (actions []string, note string)
	ServiceAction(ctx context.Context, action string) (string, error)
	ToolsBackend
}

// ToolRow is one tool of an adapter with its effective storage policy.
type ToolRow struct {
	Name  string
	Calls int64
	// Input and Output are policy modes (full, clip:N, drop, summary).
	Input, Output           string
	IndexInput, IndexOutput bool
	// Source is built-in, user, user+built-in or default; Pattern the
	// matching entry's glob.
	Source, Pattern string
}

// ToolsBackend lists an adapter's tools for the tool policy editor.
type ToolsBackend interface {
	Tools(ctx context.Context, adapter string) ([]ToolRow, error)
}
