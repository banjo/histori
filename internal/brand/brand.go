// Package brand holds the product name and every identifier derived from it.
// Renaming the tool means changing this file, go.mod and cmd/<name>.
package brand

import "strings"

const (
	// Name is the binary, config dir, data dir and keyring service name.
	Name = "histori"
	// Repo is the GitHub repository ("owner/name") releases come from.
	Repo = "banjo/histori"
	// RepoURL is the project's home, linked from the landing page.
	RepoURL = "https://github.com/" + Repo
	// ReleasesURL lists every published release.
	ReleasesURL = RepoURL + "/releases"
	// DefaultServer is the hosted instance `login` uses when no server is
	// given or configured.
	DefaultServer = "https://histori.banjoanton.com"
	// EnvPrefix prefixes every environment variable (HISTORI_DATA, ...).
	EnvPrefix = "HISTORI"
	// ProtocolHeader carries the sync protocol version on every /v1 request.
	ProtocolHeader = "Histori-Protocol"
	// ProtocolVersion is the only sync protocol version this build speaks.
	ProtocolVersion = "1"
	// ClientHeader is the CSRF marker header for cookie-authenticated calls.
	ClientHeader = "Histori-Client"
	// CookieName is the browser session cookie.
	CookieName = Name + "_session"
	// KeyringService is the OS keyring service name.
	KeyringService = Name
	// KeyCheckPlaintext is sealed under the account key to verify it.
	KeyCheckPlaintext = Name + "-key-check-v1"
	// ServiceLabel is the macOS LaunchAgent label (and plist file name).
	ServiceLabel = "app." + Name + ".watch"
	// ServiceUnit is the systemd user unit name.
	ServiceUnit = Name + ".service"
)

// Env returns the full environment variable name for suffix, e.g.
// Env("DATA") == "HISTORI_DATA".
func Env(suffix string) string { return EnvPrefix + "_" + strings.ToUpper(suffix) }
