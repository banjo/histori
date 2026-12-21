// Package adapter defines the single extension point for harnesses: an
// Adapter enumerates source stores, reports which sessions changed, and
// reads them as normalized model deltas. Adapters never write to sources.
package adapter

import (
	"context"
	"time"

	"github.com/banjo/histori/internal/model"
)

// Host identifies the machine doing the ingest.
type Host struct {
	ID   string
	Name string
}

// Source is one store an adapter reads, e.g. one state.db or opencode.db.
type Source struct {
	// ID is stable for the store on this host, e.g. "hermes:default".
	ID      string
	Harness model.Harness
	Path    string
	Profile string
	Host    Host
}

// UID builds the session UID for a native ID in this source.
func (s Source) UID(nativeID string) string {
	return model.SessionUID(s.Harness, s.Host.ID, s.Profile, nativeID)
}

// Revision is an opaque change marker the adapter compares; the engine only
// stores it.
type Revision = string

// Checkpoint is opaque adapter state that lets Read return an append-only
// delta instead of a full replace.
type Checkpoint = string

// SessionRef is a session Changed reports.
type SessionRef struct {
	NativeID string
	Revision Revision
	// Gone means the session was known but no longer exists in the source.
	Gone bool
	// OutOfScope means the session exists but the adapter config excludes it.
	OutOfScope bool
}

// Delta is the result of reading one session.
type Delta struct {
	Session model.Session
	// Replace means Messages is the complete visible transcript; otherwise
	// Messages are appended after what the checkpoint covered.
	Replace    bool
	Messages   []model.Message
	Checkpoint Checkpoint
	Revision   Revision
}

// Config is an adapter's own TOML section ([adapters.<name>]). The value
// returned by Adapter.Config is a pointer the loader decodes into.
type Config interface {
	IsEnabled() bool
	Validate() error
	// Describe returns "key = value" lines for `histori config show`.
	Describe() []string
}

// Adapter reads one harness.
type Adapter interface {
	// Name is the config section name, e.g. "hermes".
	Name() string
	Harness() model.Harness
	// Config returns a pointer to the adapter's config, pre-filled with
	// defaults, for the loader to decode into.
	Config() Config
	Sources(ctx context.Context, host Host) ([]Source, error)
	// WatchPaths are the paths whose changes trigger an ingest. A file
	// path counts on its own (its directory is watched). A path ending in
	// os.PathSeparator is a directory: any file directly in it counts, and
	// a directory created in it later is followed too. Watches are not
	// recursive otherwise; the engine's poll covers the rest.
	WatchPaths(src Source) []string
	// Changed compares the source against known revisions (by native ID) and
	// returns sessions whose revision differs, plus known sessions that are
	// gone or out of scope.
	Changed(ctx context.Context, src Source, known map[string]Revision) ([]SessionRef, error)
	Read(ctx context.Context, src Source, ref SessionRef, from Checkpoint) (Delta, error)
}

// MetaReader is implemented by an adapter that can re-read session
// metadata on its own: the session row as Read returns it, without
// reading any message. The ingest engine uses it to fill metadata that an
// older mapping did not store (the metadata backfill).
type MetaReader interface {
	// MetaVersion is the version of the adapter's metadata mapping. It
	// goes up whenever the adapter starts storing more metadata, so
	// sessions read with a lower version get their metadata re-read.
	MetaVersion() int
	// ReadMeta reads the sessions of nativeIDs, a batch at a time, and
	// returns them by native ID. Sessions that no longer exist are absent.
	ReadMeta(ctx context.Context, src Source, nativeIDs []string) (map[string]model.Session, error)
}

// MetaBatch is how many sessions a MetaReader reads per source connection.
const MetaBatch = 100

// MaxHold is the longest any adapter may keep a source connection open.
const MaxHold = 2 * time.Second
