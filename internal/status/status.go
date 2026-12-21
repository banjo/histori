// Package status collects what `histori status`, `service status` and the
// status dashboard show: the background service, sync, the last sync, the
// outbox, the index and the devices. Every source is injected, so the
// collector runs in tests without systemd, a keyring or a server.
package status

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/logfile"
	"github.com/banjo/histori/internal/service"
	"github.com/banjo/histori/internal/syncclient"
)

// DevicesTimeout bounds the device list fetch.
const DevicesTimeout = 3 * time.Second

// Sync states.
const (
	SyncLocal      = "local"      // no server configured
	SyncSignedOut  = "signed-out" // a server but no token
	SyncNoKey      = "no-key"     // signed in, no account key
	SyncConfigured = "configured" // signed in with the account key
	SyncUnknown    = "unknown"    // the keyring could not be read
)

// Report is everything status shows.
type Report struct {
	Service  Service   `json:"service"`
	Sync     Sync      `json:"sync"`
	LastSync *LastSync `json:"last_sync"`
	Outbox   *int64    `json:"outbox"`
	Index    Index     `json:"index"`
	Devices  *Devices  `json:"devices,omitempty"`
	// Push is the push policy and what it withholds (nil: not collected).
	Push *Push `json:"push,omitempty"`
	// Upgrade is the last release check (nil: off, a dev build, or never
	// checked).
	Upgrade *Upgrade `json:"upgrade,omitempty"`
	// Errors are the errors in histori.log over the last ErrorWindow
	// (nil: not collected).
	Errors *Errors `json:"errors,omitempty"`
	// At is when the report was collected.
	At time.Time `json:"at"`
}

// Service is the background service's state.
type Service struct {
	Supported    bool   `json:"supported"`
	Installed    bool   `json:"installed"`
	Running      bool   `json:"running"`
	Kind         string `json:"kind,omitempty"`
	Path         string `json:"path,omitempty"`
	Detail       string `json:"detail,omitempty"`
	Binary       string `json:"binary,omitempty"`
	BinaryExists bool   `json:"binary_exists"`
	// Current is the binary running now; Installed services point at
	// Binary, which may differ.
	Current string   `json:"current_binary,omitempty"`
	LogPath string   `json:"log_path,omitempty"`
	Error   string   `json:"error,omitempty"`
	Warning []string `json:"warnings,omitempty"`
}

// Sync is whether this machine syncs.
type Sync struct {
	State  string `json:"state"`
	Server string `json:"server,omitempty"`
	KeySet bool   `json:"key_set_up"`
	Error  string `json:"error,omitempty"`
}

// LastSync is the last successful sync.
type LastSync struct {
	Never bool          `json:"never"`
	At    *time.Time    `json:"at,omitempty"`
	Ago   time.Duration `json:"-"`
}

// Index is the local index.
type Index struct {
	Path     string `json:"path"`
	Exists   bool   `json:"exists"`
	Sessions int64  `json:"sessions"`
	Bytes    int64  `json:"bytes"`
	Error    string `json:"error,omitempty"`
}

// Push is what this machine uploads ([sync] in the config) and what the
// index keeps local.
type Push struct {
	// Mode is "all", "off" (pull-only) or "rules".
	Mode  string `json:"mode"`
	Rules int    `json:"rules,omitempty"`
	index.PushCounts
	// Releasable withheld sessions the current rules allow (`sync
	// backfill` pushes them).
	Releasable int `json:"releasable"`
	// ServiceStale: the running service started with another policy.
	ServiceStale bool `json:"service_restart_needed,omitempty"`
}

// Upgrade is whether a newer release exists, from the cached check.
type Upgrade struct {
	Current   string     `json:"current"`
	Latest    string     `json:"latest"`
	Available bool       `json:"available"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// Command upgrades this install.
	Command string `json:"command"`
}

// ErrorWindow is how far back status looks for errors in the log.
const ErrorWindow = 24 * time.Hour

// Errors are the recent errors in histori.log, from every command and
// the service.
type Errors struct {
	// Count is the number of errors within ErrorWindow.
	Count int            `json:"last_24h"`
	Last  *logfile.Entry `json:"last,omitempty"`
	Log   string         `json:"log"`
	Error string         `json:"error,omitempty"`
}

// PushConfig is the configured push policy (Deps.Push).
type PushConfig struct {
	Mode  string
	Rules int
	// Fingerprint of the policy for this host ("" if the host ID is not
	// known yet).
	Fingerprint string
}

// Device is one signed-in machine.
type Device struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	LastUsed    *time.Time `json:"last_used,omitempty"`
	Current     bool       `json:"current"`
}

// Devices is the account's device list.
type Devices struct {
	List    []Device `json:"list"`
	Skipped string   `json:"skipped,omitempty"` // why the list was not fetched
	Error   string   `json:"error,omitempty"`
}

// Deps are the collector's sources.
type Deps struct {
	// Service describes this user's service (nil: unsupported, see
	// ServiceErr).
	Service    *service.Manager
	ServiceErr error
	// IndexPath is the index file; it is opened read-only, never created.
	IndexPath string
	// Keys reports the server and whether the account key is set up; it
	// reads the OS keyring.
	Keys func() (server string, keyOK bool, err error)
	// SignedIn reports whether a device token exists for server (keyring).
	SignedIn func(server string) bool
	// Account reports the server from the account file only (no keyring).
	Account func() (server string, ok bool)
	// Devices lists the account's devices (network).
	Devices func(ctx context.Context) ([]Device, error)
	Now     func() time.Time
	// Push is the configured push policy (nil: not reported).
	Push *PushConfig
	// Upgrade reports the release check (nil: not reported); offline
	// means the cache only, no request.
	Upgrade func(ctx context.Context, offline bool) *Upgrade
	// LogPath is histori.log ("": errors not reported).
	LogPath string
}

// Options choose what Collect may touch.
type Options struct {
	// Offline skips the device list (no network).
	Offline bool
	// NoKeyring skips everything that reads the keyring; sync state comes
	// from the account file alone.
	NoKeyring bool
	// NoService skips the service manager (no systemctl/launchctl).
	NoService bool
}

// Collect gathers a report. It only reads, and records what it cannot
// read instead of failing.
func Collect(ctx context.Context, d Deps, o Options) Report {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	r := Report{At: now()}
	if !o.NoService {
		r.Service = collectService(ctx, d)
	}
	r.Sync = collectSync(d, o)
	r.Index.Path = d.IndexPath
	if d.Push != nil {
		r.Push = &Push{Mode: d.Push.Mode, Rules: d.Push.Rules}
	}
	collectIndex(ctx, d, now(), &r)
	if d.Upgrade != nil {
		r.Upgrade = d.Upgrade(ctx, o.Offline)
	}
	if d.LogPath != "" {
		e := &Errors{Log: d.LogPath}
		var err error
		if e.Count, e.Last, err = logfile.Errors(d.LogPath, now().Add(-ErrorWindow)); err != nil {
			e.Error = err.Error()
		}
		r.Errors = e
	}
	switch {
	case o.Offline:
		r.Devices = &Devices{Skipped: "offline"}
	case r.Sync.State != SyncConfigured && r.Sync.State != SyncNoKey:
		r.Devices = &Devices{Skipped: "not signed in"}
	case d.Devices != nil:
		dctx, cancel := context.WithTimeout(ctx, DevicesTimeout)
		list, err := d.Devices(dctx)
		cancel()
		r.Devices = &Devices{List: list}
		if err != nil {
			r.Devices.Error = err.Error()
		}
		if r.Devices.List == nil {
			r.Devices.List = []Device{}
		}
	}
	return r
}

func collectService(ctx context.Context, d Deps) Service {
	if d.Service == nil {
		s := Service{}
		if d.ServiceErr != nil {
			s.Error = d.ServiceErr.Error()
		}
		return s
	}
	m := d.Service
	s := Service{Supported: true, Kind: m.Kind(), Path: m.Path(), Current: m.Binary}
	if m.GOOS == "darwin" {
		s.LogPath = m.LogPath()
	}
	st, err := m.Status(ctx)
	if err != nil {
		s.Error = err.Error()
		return s
	}
	s.Installed, s.Running, s.Detail = st.Installed, st.Running, st.Detail
	s.Binary, s.BinaryExists = st.Binary, st.BinaryExists
	if st.Path != "" {
		s.Path = st.Path
	}
	if st.Installed {
		switch {
		case st.Binary == "":
			s.Warning = append(s.Warning, fmt.Sprintf("cannot read the binary from %s; run `%s service install` again", st.Path, brand.Name))
		case !st.BinaryExists:
			s.Warning = append(s.Warning, fmt.Sprintf("this file no longer exists (moved or upgraded?); run `%s service install` again", brand.Name))
		}
	}
	return s
}

func collectSync(d Deps, o Options) Sync {
	if o.NoKeyring {
		if d.Account == nil {
			return Sync{State: SyncLocal}
		}
		if u, ok := d.Account(); ok {
			// Signed in once; whether the key is set up needs the keyring.
			return Sync{State: SyncConfigured, Server: u}
		}
		return Sync{State: SyncLocal}
	}
	if d.Keys == nil {
		return Sync{State: SyncLocal}
	}
	u, keyOK, err := d.Keys()
	switch {
	case err != nil:
		return Sync{State: SyncUnknown, Server: u, Error: err.Error()}
	case keyOK:
		return Sync{State: SyncConfigured, Server: u, KeySet: true}
	case u == "":
		return Sync{State: SyncLocal}
	case d.SignedIn != nil && d.SignedIn(u):
		return Sync{State: SyncNoKey, Server: u}
	default:
		return Sync{State: SyncSignedOut, Server: u}
	}
}

func collectIndex(ctx context.Context, d Deps, now time.Time, r *Report) {
	path := d.IndexPath
	if path == "" {
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		return
	}
	r.Index.Exists = true
	r.Index.Bytes = st.Size()
	if wal, err := os.Stat(path + "-wal"); err == nil {
		r.Index.Bytes += wal.Size()
	}
	idx, err := index.OpenReadOnly(ctx, path)
	if err != nil {
		r.Index.Error = err.Error()
		return
	}
	defer idx.Close()
	if n, err := idx.SessionCount(ctx); err == nil {
		r.Index.Sessions = n
	} else {
		r.Index.Error = err.Error()
	}
	if last, err := idx.GetStateInt(ctx, syncclient.StateLastSync); err == nil {
		if last == 0 {
			r.LastSync = &LastSync{Never: true}
		} else {
			t := time.Unix(last, 0)
			r.LastSync = &LastSync{At: &t, Ago: now.Sub(t).Round(time.Second)}
		}
	}
	if n, err := idx.OutboxCount(ctx); err == nil {
		r.Outbox = &n
	}
	if p := r.Push; p != nil {
		// An index older than this build has no push state: no counts.
		if c, err := idx.PushCounts(ctx); err == nil {
			p.PushCounts = c
		}
		if n, err := idx.GetStateInt(ctx, index.StatePushReleasable); err == nil {
			p.Releasable = int(n)
		}
		svc, err := idx.GetState(ctx, index.StatePushPolicyService)
		p.ServiceStale = err == nil && r.Service.Running && svc != "" && d.Push.Fingerprint != "" && svc != d.Push.Fingerprint
	}
}

// RenderSync prints the sync, last sync and outbox lines of `service
// status` (the text predates this package and is kept byte for byte),
// then the push lines when the policy withholds anything.
func RenderSync(w io.Writer, r Report) {
	RenderSyncState(w, r)
	if p := r.Push; p != nil && (p.Mode != "all" || p.Total() > 0 || p.ServiceStale) {
		RenderPush(w, r)
	}
}

// RenderPush prints the push and withheld lines.
func RenderPush(w io.Writer, r Report) {
	p := r.Push
	if p == nil {
		return
	}
	switch p.Mode {
	case "off":
		fmt.Fprintln(w, "push:      off (pull-only): this machine's sessions stay local")
	case "rules":
		fmt.Fprintf(w, "push:      by rules (%d)\n", p.Rules)
	default:
		fmt.Fprintln(w, "push:      all")
	}
	line := fmt.Sprintf("withheld:  %d local-only, %d stopped", p.LocalOnly, p.Stopped)
	if p.Unpushed > 0 {
		line += fmt.Sprintf(", %d unpushed", p.Unpushed)
	}
	fmt.Fprintln(w, line)
	if p.Releasable > 0 {
		fmt.Fprintf(w, "           %d withheld sessions are now allowed by your rules: run `%s sync backfill`\n", p.Releasable, brand.Name)
	}
	if p.ServiceStale {
		fmt.Fprintf(w, "           push rules changed; restart the service (`%s service restart`)\n", brand.Name)
	}
}

// RenderSyncState prints the sync, last sync and outbox lines.
func RenderSyncState(w io.Writer, r Report) {
	s := r.Sync
	switch s.State {
	case SyncUnknown:
		fmt.Fprintf(w, "sync:      unknown (%s)\n", s.Error)
	case SyncConfigured:
		fmt.Fprintf(w, "sync:      configured (%s, key set up)\n", s.Server)
	case SyncSignedOut:
		fmt.Fprintf(w, "sync:      not configured: run `%s login %s` and `%s setup`\n", brand.Name, s.Server, brand.Name)
	case SyncNoKey:
		fmt.Fprintf(w, "sync:      signed in to %s but no account key: run `%s setup`\n", s.Server, brand.Name)
	default:
		fmt.Fprintf(w, "sync:      not configured (local only): run `%s login <server>` and `%s setup`\n", brand.Name, brand.Name)
	}
	if r.Index.Path == "" {
		return
	}
	if !r.Index.Exists {
		fmt.Fprintln(w, "index:     none yet")
		return
	}
	if r.Index.Error != "" && r.LastSync == nil && r.Outbox == nil {
		fmt.Fprintf(w, "index:     unreadable (%s)\n", r.Index.Error)
		return
	}
	if l := r.LastSync; l != nil {
		if l.Never {
			fmt.Fprintln(w, "last sync: never")
		} else {
			fmt.Fprintf(w, "last sync: %s (%s ago)\n", l.At.Local().Format(time.DateTime), l.Ago)
		}
	}
	if r.Outbox != nil {
		fmt.Fprintf(w, "outbox:    %d pending\n", *r.Outbox)
	}
}

// RenderErrors prints the errors line when the log has errors within
// ErrorWindow.
func RenderErrors(w io.Writer, r Report) {
	e := r.Errors
	if e == nil || e.Last == nil {
		return
	}
	what := e.Last.Err
	if what == "" {
		what = e.Last.Msg
	}
	if e.Last.Cmd != "" {
		what = e.Last.Cmd + ": " + what
	}
	if rs := []rune(what); len(rs) > 160 {
		what = string(rs[:159]) + "…"
	}
	noun := "errors"
	if e.Count == 1 {
		noun = "error"
	}
	fmt.Fprintf(w, "errors:    %d %s in the last 24h, last %s (%s ago): %s\n", e.Count, noun,
		e.Last.Time.Local().Format(time.DateTime), r.At.Sub(e.Last.Time).Round(time.Second), what)
	fmt.Fprintf(w, "           run `%s logs --errors` for all of them\n", brand.Name)
}

// ExitCode is `service status`'s exit code for the report: 0 running,
// 3 stopped, 4 not installed.
func (s Service) ExitCode() int {
	switch {
	case !s.Installed:
		return 4
	case s.Running:
		return 0
	}
	return 3
}

// RenderService prints the service lines of `service status` (text kept
// byte for byte from before this package).
func RenderService(w io.Writer, s Service) {
	switch {
	case !s.Installed:
		fmt.Fprintf(w, "service:   not installed (run `%s service install`)\n", brand.Name)
	case s.Running:
		fmt.Fprintf(w, "service:   installed, running (%s %s)\n", s.Kind, s.Path)
	default:
		fmt.Fprintf(w, "service:   installed, stopped: %s (%s %s)\n", s.Detail, s.Kind, s.Path)
	}
	if !s.Installed {
		return
	}
	fmt.Fprintf(w, "binary:    %s\n", s.Binary)
	for _, warn := range s.Warning {
		fmt.Fprintf(w, "           warning: %s\n", warn)
	}
	if s.Binary != "" && s.BinaryExists && s.Binary != s.Current {
		fmt.Fprintf(w, "           note: you are running %s; `%s service install` points the service at it\n", s.Current, brand.Name)
	}
	if s.LogPath != "" {
		fmt.Fprintf(w, "log:       %s\n", s.LogPath)
	}
}

// Render prints the status block of `histori status`.
func Render(w io.Writer, r Report) {
	s := r.Service
	switch {
	case !s.Supported:
		fmt.Fprintf(w, "service:   %s\n", firstNonEmpty(s.Error, "not supported on this system"))
	case s.Error != "":
		fmt.Fprintf(w, "service:   unknown (%s)\n", s.Error)
	default:
		RenderService(w, s)
	}
	RenderSync(w, r)
	RenderErrors(w, r)
	if r.Index.Exists {
		fmt.Fprintf(w, "index:     %d sessions, %s (%s)\n", r.Index.Sessions, HumanBytes(r.Index.Bytes), r.Index.Path)
	}
	if d := r.Devices; d != nil {
		switch {
		case d.Skipped != "":
			fmt.Fprintf(w, "devices:   - (%s)\n", d.Skipped)
		case d.Error != "":
			fmt.Fprintf(w, "devices:   unavailable (%s)\n", d.Error)
		case len(d.List) == 0:
			fmt.Fprintln(w, "devices:   none")
		default:
			var names []string
			for _, dev := range d.List {
				n := dev.Name
				if dev.Description != "" {
					n += " [" + dev.Description + "]"
				}
				if dev.Current {
					n += " (this machine)"
				}
				names = append(names, n)
			}
			fmt.Fprintf(w, "devices:   %s\n", strings.Join(names, ", "))
		}
	}
	if u := r.Upgrade; u != nil && u.Available {
		fmt.Fprintf(w, "upgrade:   %s available (run: %s)\n", u.Latest, u.Command)
	}
}

// HumanBytes formats a byte count with binary units ("12.3 MB").
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
