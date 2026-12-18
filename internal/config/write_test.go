package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSetHostTags(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"new file", "", "[host]\ntags = [\"jobb\"]\n"},
		{"append section", "# my config\nhost_name = \"work\"\n\n[server]\nurl = \"https://x\" # sync\n",
			"# my config\nhost_name = \"work\"\n\n[server]\nurl = \"https://x\" # sync\n\n[host]\ntags = [\"jobb\"]\n"},
		{"no trailing newline", "host_name = \"w\"", "host_name = \"w\"\n\n[host]\ntags = [\"jobb\"]\n"},
		{"insert into section", "[host]\n# machine tags\n\n[server]\nurl = \"\"\n",
			"[host]\ntags = [\"jobb\"]\n# machine tags\n\n[server]\nurl = \"\"\n"},
		{"replace keeps comment", "[host] # this box\n  tags = [\"old\"] # defaults\n[server]\n",
			"[host] # this box\n  tags = [\"jobb\"] # defaults\n[server]\n"},
		{"replace multi-line", "[host]\ntags = [\n  \"a\", # first\n  \"b]\",\n]\nx = 1\n[adapters.hermes]\ntags = 2\n",
			"[host]\ntags = [\"jobb\"]\nx = 1\n[adapters.hermes]\ntags = 2\n"},
		{"other tables named tags untouched", "[adapters.fake]\ntags = [\"zz\"]\n[host]\n",
			"[adapters.fake]\ntags = [\"zz\"]\n[host]\ntags = [\"jobb\"]\n"},
	}
	for _, c := range cases {
		got, err := setHostTagsText(c.in, []string{"jobb"})
		if err != nil || got != c.want {
			t.Errorf("%s:\n got %q (%v)\nwant %q", c.name, got, err, c.want)
		}
	}
	for _, bad := range []string{"host = { tags = [] }\n", "host.tags = []\n", "[host]\ntags = \"x\"\n", "[host]\ntags = [\n"} {
		if got, err := setHostTagsText(bad, []string{"a"}); err == nil {
			// The writer's verification catches what the text edit misses.
			p := filepath.Join(t.TempDir(), "c.toml")
			os.WriteFile(p, []byte(bad), 0o600)
			if err := SetHostTags(p, []string{"a"}); err == nil {
				t.Errorf("%q: edited to %q without error", bad, got)
			}
		}
	}
}

func TestSetHostTagsFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "config.toml")
	if err := SetHostTags(p, []string{"jobb", "laptop"}); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil || !reflect.DeepEqual(c.Host.Tags, []string{"jobb", "laptop"}) {
		t.Fatalf("%+v %v", c, err)
	}
	os.Remove(p)
	if err := os.WriteFile(p, []byte("# keep me\nhost_name = \"w\"\n[host]\ntags = [\"jobb\"]\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := SetHostTags(p, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(b), "# keep me\nhost_name = \"w\"\n[host]\ntags = []") {
		t.Fatalf("rewritten: %q", b)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}
	if _, err := Load(write(t, "[host]\ntags = [\"bad tag\"]\n")); err == nil {
		t.Fatal("invalid host tag accepted")
	}
	c, err = Load(write(t, "[host]\ntags = [\"Jobb\", \"jobb\"]\n"))
	if err != nil || !reflect.DeepEqual(c.Host.Tags, []string{"jobb"}) {
		t.Fatalf("not normalized: %+v %v", c, err)
	}
}
