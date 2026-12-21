package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/adapter/opencode"
	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/logfile"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/redact"
	"github.com/banjo/histori/internal/ui"
	"github.com/banjo/histori/internal/upgrade"
)

// app holds lazily loaded shared state for one CLI invocation.
type app struct {
	cfgPath string
	stdin   io.Reader
	out     io.Writer
	errOut  io.Writer
	// mode is how this invocation renders and whether it may prompt.
	mode ui.Mode

	cfg      *config.Config
	adapters []adapter.Adapter
	host     *adapter.Host
	idx      *index.Index

	lines *bufio.Reader

	// programOpts are added to every full-screen program (tests give a
	// window size, which a non-terminal output does not report).
	programOpts []tea.ProgramOption

	// sleep waits between device-code polls; tests make it instant.
	sleep func(context.Context, time.Duration) error

	// run runs harness commands (resume's probe and import) and launch
	// hands the terminal to a harness; nil means the real ones.
	run    adapter.Runner
	launch func(adapter.Command) error

	// upgradeCheck is the release check made during this invocation.
	upgradeCheck *upgrade.Cache

	// cmdName is the command being run ("sync", "service install"); it
	// goes on every log line.
	cmdName string
	logw    *logfile.Writer
	logger  *slog.Logger
}

func (a *app) close() {
	if a.idx != nil {
		a.idx.Close()
	}
	if a.logw != nil {
		a.logw.Close()
	}
}

// log is the persistent log in the data dir (histori.log, rotated by
// size). It records errors and what ingest and sync did, for debugging
// after the fact; without a data dir it discards.
func (a *app) log() *slog.Logger {
	if a.logger != nil {
		return a.logger
	}
	a.logger = slog.New(slog.DiscardHandler)
	if dir, err := a.dataDir(); err == nil {
		if w, err := logfile.Open(logfile.Path(dir)); err == nil {
			a.logw = w
			l := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
			if a.cmdName != "" {
				l = l.With("cmd", a.cmdName)
			}
			a.logger = l.With("pid", os.Getpid())
		}
	}
	return a.logger
}

// config loads the config file and applies adapter sections.
func (a *app) config() (*config.Config, error) {
	if a.cfg != nil {
		return a.cfg, nil
	}
	cfg, err := config.Load(a.configPath())
	if err != nil {
		return nil, err
	}
	adapters := []adapter.Adapter{hermes.New(), opencode.New()}
	if err := cfg.Configure(adapters); err != nil {
		return nil, err
	}
	a.cfg, a.adapters = cfg, adapters
	return cfg, nil
}

func (a *app) dataDir() (string, error) {
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	return cfg.DataPath(), nil
}

func (a *app) hostInfo() (adapter.Host, error) {
	if a.host != nil {
		return *a.host, nil
	}
	cfg, err := a.config()
	if err != nil {
		return adapter.Host{}, err
	}
	h, err := config.LoadHost(cfg.DataPath(), cfg.HostName)
	if err != nil {
		return adapter.Host{}, err
	}
	a.host = &h
	return h, nil
}

// index opens the local index and sets the record ID key.
func (a *app) index(ctx context.Context) (*index.Index, error) {
	if a.idx != nil {
		return a.idx, nil
	}
	dir, err := a.dataDir()
	if err != nil {
		return nil, err
	}
	idx, err := index.Open(ctx, filepath.Join(dir, "index.db"))
	if err != nil {
		return nil, err
	}
	cfg := a.cfg // loaded by dataDir
	idx.SetFTSPolicy(func(h model.Harness, tool string) (bool, bool) {
		r := cfg.Policy(string(h)).For(tool)
		return r.IndexInput, r.IndexOutput
	})
	key, err := a.idKey(ctx)
	if err != nil {
		idx.Close()
		return nil, err
	}
	idx.SetIDKey(key)
	// Without a host file yet nothing is local (and none is created here).
	if id, ok := a.knownHostID(); ok {
		idx.SetHostID(id)
	}
	if err := a.installPushPolicy(ctx, idx); err != nil {
		idx.Close()
		return nil, err
	}
	a.idx = idx
	return idx, nil
}

// installPushPolicy makes the index ask [sync] before queueing any of
// this machine's sessions, and applies a changed policy to the stored
// ones (once per change). Without a host ID the policy cannot tell own
// sessions from pulled ones: that fails unless [sync] withholds nothing.
func (a *app) installPushPolicy(ctx context.Context, idx *index.Index) error {
	pol := a.cfg.Sync
	host, err := a.hostInfo()
	if err != nil {
		if pol.IsDefault() {
			return nil
		}
		return fmt.Errorf("[sync] needs this machine's host ID: %w", err)
	}
	idx.SetPushPolicy(func(s model.Session, parentWithheld bool) bool {
		return s.HostID != host.ID || pol.Allow(s, parentWithheld)
	})
	res, ran, err := idx.Reconcile(ctx, host.ID, pol.Fingerprint(host.ID))
	if err != nil || !ran {
		return err
	}
	if n := res.Withheld(); n > 0 {
		fmt.Fprintf(a.errOut, "push rules changed: %d sessions of this machine stopped syncing", n)
		if res.Stopped > 0 {
			fmt.Fprintf(a.errOut, " (%d were already on the server and stay there and on your other machines; `%s` removes them)\n",
				res.Stopped, unpushHint)
		} else {
			fmt.Fprintln(a.errOut, " (none of them was on the server)")
		}
	}
	return nil
}

// idKey is the record ID HMAC key: derived from the account key once set
// up, else a per-host dev key.
func (a *app) idKey(ctx context.Context) ([]byte, error) {
	if k, ok, err := a.accountIDKey(ctx); err != nil || ok {
		return k, err
	}
	dir, err := a.dataDir()
	if err != nil {
		return nil, err
	}
	return config.DevIDKey(dir)
}

func (a *app) engine(ctx context.Context) (*ingest.Engine, error) {
	cfg, err := a.config()
	if err != nil {
		return nil, err
	}
	idx, err := a.index(ctx)
	if err != nil {
		return nil, err
	}
	host, err := a.hostInfo()
	if err != nil {
		return nil, err
	}
	// Clipping is the storage policy's job (after redaction), not the
	// redactor's.
	r, err := redact.New(cfg.RedactPatterns, 0)
	if err != nil {
		return nil, err
	}
	return &ingest.Engine{Index: idx, Adapters: a.adapters, Redactor: r, Policies: cfg.Policies(), Host: host,
		HostTags: cfg.Host.Tags}, nil
}

// stdinTTY reports whether r is an interactive terminal; tests replace it.
var stdinTTY = func(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// interactive reports whether the CLI may ask questions on stdin; never
// in plain mode.
func (a *app) interactive() bool { return !a.mode.Plain && stdinTTY(a.stdin) }

// configPath is the config file this invocation reads and writes.
func (a *app) configPath() string {
	if a.cfgPath != "" {
		return a.cfgPath
	}
	return config.DefaultPath()
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// unpushHint is the command that removes server copies of sessions that
// stopped syncing.
var unpushHint = brand.Name + " sync unpush --stopped"

// knownHostID is this machine's host ID if it has one already; unlike
// hostInfo it never creates the host file (status must not write).
func (a *app) knownHostID() (string, bool) {
	if a.host != nil {
		return a.host.ID, true
	}
	dir, err := a.dataDir()
	if err != nil {
		return "", false
	}
	if _, err := os.Stat(config.HostPath(dir)); err != nil {
		return "", false
	}
	h, err := a.hostInfo()
	return h.ID, err == nil
}

// pushHint ends setup with what this machine uploads and how to change it.
func (a *app) pushHint(w io.Writer) {
	cfg, err := a.config()
	if err != nil {
		return
	}
	if cfg.Sync.Mode() == "all" {
		fmt.Fprintf(w, "this machine uploads its own sessions; `%s sync push off` keeps them local (pull-only)\n", brand.Name)
		return
	}
	fmt.Fprintf(w, "this machine keeps sessions local by [sync] in %s; `%s sync status` shows what it uploads\n", a.configPath(), brand.Name)
}
