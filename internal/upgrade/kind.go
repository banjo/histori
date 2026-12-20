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

// GoInstallCommand reinstalls a go install build at the latest version.
const GoInstallCommand = "go install github.com/banjo/" + brand.Name + "/cmd/" + brand.Name + "@latest"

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

// Command is what upgrades a binary of this kind.
func (k Kind) Command() string {
	switch k {
	case KindRelease:
		return brand.Name + " upgrade"
	case KindHomebrew:
		return "brew upgrade " + brand.Name + " && " + brand.Name + " service restart"
	case KindGoInstall:
		return GoInstallCommand
	}
	return "curl -fsSL " + InstallScriptURL + " | sh"
}

// Refusal says why `histori upgrade` leaves a binary of this kind alone
// and what to run instead ("" for KindRelease).
func (k Kind) Refusal(path, ver string) string {
	switch k {
	case KindHomebrew:
		return fmt.Sprintf("%s is managed by Homebrew (%s); run: %s", brand.Name, path, k.Command())
	case KindGoInstall:
		return fmt.Sprintf("%s was installed with go install (%s); run: %s", brand.Name, ver, k.Command())
	case KindDev:
		return fmt.Sprintf("this is a development build (%s); upgrade only replaces release builds; reinstall with the install script: %s", ver, InstallScriptURL)
	}
	return ""
}
