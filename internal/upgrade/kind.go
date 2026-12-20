package upgrade

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/banjo/histori/internal/brand"
)

// Kind is how a histori binary was installed, which decides who may
// replace it.
type Kind string

// Install kinds.
const (
	// KindRelease is a release archive (install script or manual
	// download): histori upgrade replaces it.
	KindRelease Kind = "release"
	// KindHomebrew lives in a Homebrew Cellar: brew owns it.
	KindHomebrew Kind = "homebrew"
	// KindGoInstall was built by `go install …@vX.Y.Z`.
	KindGoInstall Kind = "go-install"
	// KindDev is any other build (a checkout, a manual workflow run).
	KindDev Kind = "dev"
)

// InstallScriptURL is the install script of the latest release.
const InstallScriptURL = brand.RepoURL + "/releases/latest/download/install.sh"

// GoModule is the main package's import path, for go install.
const GoModule = "github.com/banjo/" + brand.Name + "/cmd/" + brand.Name

// GoInstallCommand reinstalls a go install build at the latest version.
const GoInstallCommand = "go install " + GoModule + "@latest"

// HomebrewFormula is the tap formula Homebrew installs and upgrades.
const HomebrewFormula = "banjo/tap/" + brand.Name

// HomebrewInstall installs histori with Homebrew, the easiest way to
// stay up to date.
const HomebrewInstall = "brew install " + HomebrewFormula

// BrewUpgradeCommand upgrades a Homebrew install by hand.
const BrewUpgradeCommand = "brew update && brew upgrade " + HomebrewFormula + " && " + brand.Name + " service restart"

var releaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// Classify tells the install kind from the binary's resolved path, the
// version set by -ldflags and the module version in the build info.
func Classify(resolvedPath, ldVersion, moduleVersion string) Kind {
	switch {
	case strings.Contains(resolvedPath, "/Cellar/"+brand.Name+"/"):
		return KindHomebrew
	case releaseVersion.MatchString(ldVersion):
		return KindRelease
	case ldVersion == "dev" && releaseVersion.MatchString(moduleVersion):
		return KindGoInstall
	}
	return KindDev
}

// Command is what upgrades a binary of this kind: histori upgrade for
// a release, Homebrew or go install binary (it runs brew or go for the
// last two), the install script for a development build.
func (k Kind) Command() string {
	switch k {
	case KindRelease, KindHomebrew, KindGoInstall:
		return brand.Name + " upgrade"
	}
	return "curl -fsSL " + InstallScriptURL + " | sh"
}

// Refusal says why `histori upgrade` cannot upgrade a binary of this
// kind and what to run instead: a development build, or a Homebrew or go
// install binary whose brew or go is not found ("" for KindRelease).
func (k Kind) Refusal(path, ver string) string {
	switch k {
	case KindHomebrew:
		return fmt.Sprintf("%s is managed by Homebrew (%s) but brew was not found; run: %s", brand.Name, path, BrewUpgradeCommand)
	case KindGoInstall:
		return fmt.Sprintf("%s was installed with go install (%s) but go is not on PATH; run: %s", brand.Name, ver, GoInstallCommand)
	case KindDev:
		return fmt.Sprintf("this is a development build (%s); upgrade only replaces release builds; reinstall with the install script: %s", ver, InstallScriptURL)
	}
	return ""
}

// HomebrewPrefix is the Homebrew prefix of a binary in
// <prefix>/Cellar/histori/<version>/bin, or "".
func HomebrewPrefix(resolvedPath string) string {
	i := strings.Index(resolvedPath, "/Cellar/"+brand.Name+"/")
	if i <= 0 {
		return ""
	}
	return resolvedPath[:i]
}

// HomebrewBinary is the path Homebrew keeps pointing at the installed
// version: <prefix>/opt/histori/bin/histori.
func HomebrewBinary(prefix string) string {
	return prefix + "/opt/" + brand.Name + "/bin/" + brand.Name
}
