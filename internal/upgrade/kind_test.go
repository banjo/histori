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
		KindHomebrew:  "histori is managed by Homebrew (/p); run: brew upgrade histori && histori service restart",
		KindGoInstall: "histori was installed with go install (v0.1.1); run: go install github.com/banjo/histori/cmd/histori@latest",
		KindDev:       "this is a development build (v0.1.1); upgrade only replaces release builds; reinstall with the install script: https://github.com/banjo/histori/releases/latest/download/install.sh",
		KindRelease:   "",
	} {
		if got := k.Refusal("/p", "v0.1.1"); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
	if KindRelease.Command() != "histori upgrade" {
		t.Error(KindRelease.Command())
	}
}
