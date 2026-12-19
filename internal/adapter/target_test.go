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
