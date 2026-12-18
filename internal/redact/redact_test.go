package redact

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/banjo/histori/internal/model"
)

func mustNew(t *testing.T, extra ...string) *Redactor {
	t.Helper()
	r, err := New(extra, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Fake credentials assembled at runtime so scanners do not flag this file.
func fake(prefix string, n int, alphabet string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for i := 0; i < n; i++ {
		b.WriteByte(alphabet[i%len(alphabet)])
	}
	return b.String()
}

const alnum = "aB3dE5fG7hJ9kL2mN4pQ6rS8tU0vWxYz"

func TestRedactTokens(t *testing.T) {
	r := mustNew(t)
	cases := []struct {
		name, in, secret string
	}{
		{"github", "token " + fake("ghp_", 36, alnum) + " end", fake("ghp_", 36, alnum)},
		{"github pat", fake("github_pat_", 40, alnum), fake("github_pat_", 40, alnum)},
		{"anthropic", "k=" + fake("sk-ant-api03-", 90, alnum), fake("sk-ant-api03-", 90, alnum)},
		{"openai", fake("sk-proj-", 70, alnum), fake("sk-proj-", 70, alnum)},
		{"aws id", "id " + fake("AKIA", 16, "ABCDEFGHIJ234567") + " x", fake("AKIA", 16, "ABCDEFGHIJ234567")},
		{"aws secret", "aws_secret_access_key = " + fake("", 40, alnum), fake("", 40, alnum)},
		{"slack", fake("xoxb-1234567890-1234567890-", 24, alnum), fake("xoxb-1234567890-1234567890-", 24, alnum)},
		{"discord bot", "DISCORD " + fake("M", 25, alnum) + "." + fake("", 6, alnum) + "." + fake("", 30, alnum), fake("M", 25, alnum)},
		{"telegram", "bot " + "123456789:AA" + fake("", 33, alnum), "123456789:AA"},
		{"bearer", "Authorization: Bearer abc.def-ghi_jkl", "abc.def-ghi_jkl"},
		{"pem", "x\n-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----\ny", "b3BlbnNzaC1rZXktdjEAAAAA"},
		{"env line", "DB_PASSWORD=hunter2hunter2\nOTHER=1", "hunter2hunter2"},
		{"api key json", `{"api_key": "s3cr3tvalue"}`, "s3cr3tvalue"},
		{"url password", "postgres://bob:pa55word@db:5432/x", "pa55word"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := r.Text(c.in)
			if strings.Contains(got, c.secret) {
				t.Fatalf("secret survived: %q", got)
			}
			if !strings.Contains(got, Mask) {
				t.Fatalf("no mask in %q", got)
			}
		})
	}
	if got := r.Text("DB_PASSWORD=x"); !strings.HasPrefix(got, "DB_PASSWORD") {
		t.Fatalf("name lost: %q", got)
	}
	plain := "just a normal sentence about tokens and keys, PATH=/usr/bin"
	if got := r.Text(plain); got != plain {
		t.Fatalf("over-redacted: %q", got)
	}
}

func TestUserPattern(t *testing.T) {
	r := mustNew(t, `corp-[0-9]{6}`, `pin (?P<secret>\d{4})`)
	got := r.Text("id corp-123456 pin 1234")
	if got != "id **** pin ****" {
		t.Fatalf("got %q", got)
	}
	if _, err := New([]string{"("}, 0); err == nil {
		t.Fatal("bad pattern accepted")
	}
}

func TestClipKeepsHeadTail(t *testing.T) {
	s := strings.Repeat("a", 40<<10) + strings.Repeat("b", 40<<10)
	got := Clip(s, 64<<10)
	if !strings.HasPrefix(got, strings.Repeat("a", 32<<10)+"\n…[clipped 16384 bytes]…\n") {
		t.Fatal("head/marker wrong")
	}
	if !strings.HasSuffix(got, strings.Repeat("b", 32<<10)) {
		t.Fatal("tail wrong")
	}
	if Clip("short", 64<<10) != "short" {
		t.Fatal("short clipped")
	}
	// Multibyte runes straddling both cut points stay valid UTF-8.
	m := strings.Repeat("é", 50<<10)
	if c := Clip(m, 64<<10); !utf8.ValidString(c) {
		t.Fatal("invalid utf8 after clip")
	}
}

func TestRedactBeforeClip(t *testing.T) {
	r := mustNew(t)
	tok := fake("ghp_", 36, alnum)
	// The token starts just before the 32 KiB head boundary.
	in := strings.Repeat("x", (32<<10)-10) + tok + strings.Repeat("y", 70<<10)
	msgs := []model.Message{{Role: model.RoleTool, Text: in, ToolCalls: nil}}
	r.Messages(msgs, nil)
	if strings.Contains(msgs[0].Text, tok[:10]) {
		t.Fatal("token prefix survived clip")
	}
	if !strings.Contains(msgs[0].Text, "[clipped") {
		t.Fatal("not clipped")
	}
}

func TestSensitivePathKeepsOnlyName(t *testing.T) {
	r := mustNew(t)
	msgs := []model.Message{
		{Role: model.RoleAssistant, ToolCalls: []model.ToolCall{{ID: "c1", Name: "read_file", Input: `{"path":"/srv/app/.env"}`}}},
		{Role: model.RoleTool, ToolCallID: "c1", Text: "HOST=x\nSOMETHING=plainvalue"},
		{Role: model.RoleAssistant, ToolCalls: []model.ToolCall{{ID: "c2", Name: "bash", Input: `{"command":"cat .env.example"}`}}},
		{Role: model.RoleTool, ToolCallID: "c2", Text: "HOST=x"},
		{Role: model.RoleTool, ToolCallID: "c0", Text: "later output"},
	}
	r.Messages(msgs, func(id string) bool { return id == "c0" })
	if msgs[0].ToolCalls[0].Name != "read_file" || strings.Contains(msgs[0].ToolCalls[0].Input, ".env") {
		t.Fatalf("call = %+v", msgs[0].ToolCalls[0])
	}
	if strings.Contains(msgs[1].Text, "plainvalue") {
		t.Fatal(".env content stored")
	}
	if msgs[3].Text != "HOST=x" {
		t.Fatal(".env.example treated as sensitive")
	}
	if msgs[4].Text != SensitivePlaceholder {
		t.Fatal("prior sensitive call ignored")
	}
	for _, in := range []string{"cat ~/.ssh/id_rsa", "openssl x509 -in server.pem", "cat ~/.aws/credentials"} {
		if !SensitiveInput(in) {
			t.Errorf("%q not sensitive", in)
		}
	}
	if SensitiveInput("ls -la src/") {
		t.Error("ls flagged")
	}
}
