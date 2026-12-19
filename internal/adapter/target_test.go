package adapter

import "testing"

func TestCommandString(t *testing.T) {
	c := Command{Path: "/bin/oc", Name: "opencode", Args: []string{"-s", "ses_1", "--prompt", "it's done", ""}}
	if got := c.String(); got != `opencode -s ses_1 --prompt 'it'\''s done' ''` {
		t.Fatalf("got %s", got)
	}
	if got := (Command{Path: "/a b/x"}).String(); got != `'/a b/x'` {
		t.Fatalf("got %s", got)
	}
}

func TestCommandEnviron(t *testing.T) {
	t.Setenv("HERMES_HOME", "")
	env := Command{Env: []string{"HERMES_HOME=/srv/h"}}.Environ()
	n := 0
	for _, kv := range env {
		if len(kv) >= 12 && kv[:12] == "HERMES_HOME=" {
			n++
			if kv != "HERMES_HOME=/srv/h" {
				t.Fatalf("got %s", kv)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d HERMES_HOME entries", n)
	}
}
