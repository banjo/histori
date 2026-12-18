package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/banjo/histori/internal/brand"
)

// Set at build time by the release workflow:
//
//	-ldflags "-X main.version=v0.1.0 -X main.commit=<sha> -X main.date=<RFC 3339>"
//
// A plain `go build` in a checkout falls back to the VCS stamp Go embeds.
var (
	version = "dev"
	commit  = ""
	date    = ""
)

// versionLine is what `histori version` prints, e.g.
// "histori v0.1.0 (commit abc1234, 2026-12-19T10:00:00Z, go1.27.3 linux/amd64)".
func versionLine() string {
	c, d, dirty := commit, date, false
	if bi, ok := debug.ReadBuildInfo(); ok && c == "" {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				c = s.Value
			case "vcs.time":
				if d == "" {
					d = s.Value
				}
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
	}
	if len(c) > 7 {
		c = c[:7]
	}
	if dirty {
		c += "-dirty"
	}
	if c == "" {
		c = "unknown"
	}
	if t, err := time.Parse(time.RFC3339, d); err == nil {
		d = t.UTC().Format(time.RFC3339)
	} else if d == "" {
		d = "unknown date"
	}
	return fmt.Sprintf("%s %s (commit %s, %s, %s %s/%s)", brand.Name, version, c, d, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}
