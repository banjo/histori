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
// Without them, the build info Go embeds fills in: the module version for
// `go install …@v0.2.0` (from the module proxy, no VCS stamp), and the VCS
// revision and time for a `go build` in a checkout.
var (
	version = "dev"
	commit  = ""
	date    = ""
)

// readBuildInfo is a seam for tests.
var readBuildInfo = debug.ReadBuildInfo

// buildVersion is the version -ldflags set ("dev" without) and the main
// module's version in the build info ("" without build info).
func buildVersion() (ldVersion, moduleVersion string) {
	if bi, ok := readBuildInfo(); ok {
		moduleVersion = bi.Main.Version
	}
	return version, moduleVersion
}

// shownVersion is this binary's version: the ldflags one, or the module
// version of a `go install …@vX` build.
func shownVersion() string {
	v, mod := buildVersion()
	if v == "dev" && mod != "" && mod != "(devel)" {
		return mod
	}
	return v
}

// versionLine is what `histori version` prints, e.g.
// "histori v0.1.0 (commit abc1234, 2026-12-19T10:00:00Z, go1.27.3 linux/amd64)".
func versionLine() string {
	v, c, d, dirty := shownVersion(), commit, date, false
	bi, ok := readBuildInfo()
	if ok && c == "" {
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
	return fmt.Sprintf("%s %s (commit %s, %s, %s %s/%s)", brand.Name, v, c, d, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}
