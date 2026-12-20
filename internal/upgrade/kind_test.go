package upgrade

import "testing"

func TestClassify(t *testing.T) {
	tmp := t.TempDir()
	for _, tc := range []struct {
		path, ld, mod string
		want          Kind
	}{
		{tmp + "/opt/homebrew/Cellar/histori/0.1.1/bin/histori", "v0.1.1", "", KindHomebrew},
		{"/home/linuxbrew/.linuxbrew/Cellar/histori/0.1.1/bin/histori", "v0.1.1", "", KindHomebrew},
		{"/home/u/.local/bin/histori", "v0.1.1", "", KindRelease},
		{"/home/u/go/bin/histori", "dev", "v0.1.1", KindGoInstall},
		{"/home/u/bin/histori", "dev-abc1234", "", KindDev},
		{"/home/u/bin/histori", "dev", "(devel)", KindDev},
		{"/home/u/go/bin/histori", "dev", "v0.1.2-0.20261220000000-abcdef123456", KindDev},
	} {
		if got := Classify(tc.path, tc.ld, tc.mod); got != tc.want {
			t.Errorf("Classify(%s, %s, %s) = %s, want %s", tc.path, tc.ld, tc.mod, got, tc.want)
		}
	}
}

func TestKindRefusal(t *testing.T) {
	for k, want := range map[Kind]string{
		KindHomebrew:  "histori is managed by Homebrew (/p) but brew was not found; run: brew update && brew upgrade banjo/tap/histori && histori service restart",
		KindGoInstall: "histori was installed with go install (v0.1.1) but go is not on PATH; run: go install github.com/banjo/histori/cmd/histori@latest",
		KindDev:       "this is a development build (v0.1.1); upgrade only replaces release builds; reinstall with the install script: https://github.com/banjo/histori/releases/latest/download/install.sh",
		KindRelease:   "",
	} {
		if got := k.Refusal("/p", "v0.1.1"); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
	for k, want := range map[Kind]string{
		KindRelease:   "histori upgrade",
		KindHomebrew:  "histori upgrade",
		KindGoInstall: "histori upgrade",
		KindDev:       "curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh",
	} {
		if got := k.Command(); got != want {
			t.Errorf("%s.Command() = %q", k, got)
		}
	}
}

func TestHomebrewPaths(t *testing.T) {
	for path, want := range map[string]string{
		"/opt/homebrew/Cellar/histori/0.1.1/bin/histori":                "/opt/homebrew",
		"/home/linuxbrew/.linuxbrew/Cellar/histori/0.1.1_1/bin/histori": "/home/linuxbrew/.linuxbrew",
		"/home/u/.local/bin/histori":                                    "",
	} {
		if got := HomebrewPrefix(path); got != want {
			t.Errorf("HomebrewPrefix(%s) = %q, want %q", path, got, want)
		}
	}
	if got := HomebrewBinary("/opt/homebrew"); got != "/opt/homebrew/opt/histori/bin/histori" {
		t.Error(got)
	}
	if GoModule != "github.com/banjo/histori/cmd/histori" {
		t.Error(GoModule)
	}
}
