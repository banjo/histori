package main

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/ui"
)

// lineReader hands out one line per Read, like a terminal in line mode.
type lineReader struct{ l []string }

func (r *lineReader) Read(p []byte) (int, error) {
	if len(r.l) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.l[0]+"\n")
	r.l = r.l[1:]
	return n, nil
}

func initApp(t *testing.T, stdin io.Reader, mode ui.Mode) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errOut bytes.Buffer
	return &app{stdin: stdin, out: &out, errOut: &errOut, mode: mode}, &out, &errOut
}

func execInit(a *app, args ...string) error {
	root := newRoot(a)
	root.SetArgs(append([]string{"init"}, args...))
	root.SetIn(a.stdin)
	root.SetOut(a.out)
	root.SetErr(a.errOut)
	return root.ExecuteContext(context.Background())
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exitError); ok {
		return ee.code
	}
	return 1
}

// TestInitAccessible runs the wizard with line prompts (--plain) and a
// scripted user.
func TestInitAccessible(t *testing.T) {
	cfgPath := configSandbox(t)
	fakeTTY(t)
	in := &lineReader{l: []string{
		"laptop", // name
		"2", "0", // agents: opencode
		"work", // host tags
		"y",    // write the config
		"n",    // sync
		"n",    // background service
	}}
	a, out, errOut := initApp(t, in, ui.Mode{Plain: true, Accessible: true})
	if err := execInit(a); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), errOut.String())
	}
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`host_name = "laptop"`, "[adapters.opencode]\nenabled = true", "[adapters.hermes]\nenabled = false", `tags = ["work"]`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("config lacks %q:\n%s\n--- output\n%s", want, b, out.String())
		}
	}
	if !strings.Contains(out.String(), "+host_name = \"laptop\"") || !strings.Contains(out.String(), "indexed: 0 sessions changed") {
		t.Fatalf("output:\n%s", out.String())
	}
	if i := strings.Index(out.String(), "\x1b["); i >= 0 {
		t.Fatalf("escape sequences in plain mode: %q", out.String()[max(0, i-80):min(len(out.String()), i+40)])
	}
}

// TestInitAbort: declining the write or pressing Ctrl-C leaves no config.
func TestInitAbort(t *testing.T) {
	cfgPath := configSandbox(t)
	// Bad flags and a missing terminal exit 2.
	a, _, _ := initApp(t, strings.NewReader(""), ui.Mode{})
	if err := execInit(a, "--yes", "--tag", "bad tag!"); exitCode(err) != 2 {
		t.Fatalf("bad tag: %v", err)
	}
	if err := execInit(a, "--yes", "--nope"); exitCode(err) != 2 {
		t.Fatalf("unknown flag: %v", err)
	}
	if err := execInit(a); exitCode(err) != 2 {
		t.Fatalf("no terminal: %v", err)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("config written by a failed init")
	}

	fakeTTY(t)
	a, out, _ := initApp(t, &lineReader{l: []string{"laptop", "0", "", "n"}}, ui.Mode{Plain: true, Accessible: true})
	err := execInit(a)
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("decline: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("config written after declining")
	}

	// The full-screen form: Ctrl-C on the first question.
	a, out, _ = initApp(t, strings.NewReader("\x03"), ui.Mode{Interactive: true, Styled: true})
	if err := execInit(a); err != errInitCanceled {
		t.Fatalf("ctrl+c: %v\n%q", err, out.String())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("config written after ctrl+c")
	}

}

// syncBuf is a bytes.Buffer safe for a program goroutine and the test.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

const (
	altOn  = "\x1b[?1049h"
	altOff = "\x1b[?1049l"
)

// outsideAlt is the output with the alternate-screen frames removed.
func outsideAlt(s string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, altOn)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		j := strings.Index(s[i:], altOff)
		if j < 0 {
			return b.String()
		}
		s = s[i+j+len(altOff):]
	}
}

var shownWord = regexp.MustCompile(`(\d+)\. ([a-z]+)`)

// mnemonicAsker answers the confirmation from the words the mnemonic
// screen showed (read off the alternate screen, as a user would).
type mnemonicAsker struct {
	wizardSetup
	out   *syncBuf
	words map[int]string
}

func (m *mnemonicAsker) Ask(prompt string) (string, error) {
	if m.words == nil {
		m.words = map[int]string{}
		for _, g := range shownWord.FindAllStringSubmatch(stripANSI(m.out.String()), -1) {
			n, _ := strconv.Atoi(g[1])
			m.words[n] = g[2]
		}
	}
	n, _ := strconv.Atoi(regexp.MustCompile(`#(\d+)`).FindStringSubmatch(prompt)[1])
	return m.words[n], nil
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[a-zA-Z~]|\x1b\][^\x07]*\x07`)

func stripANSI(s string) string { return ansiRe.ReplaceAllString(s, " ") }

// TestInitMnemonic: a new account key's words appear only on the
// alternate screen, and in no file under HOME.
func TestInitMnemonic(t *testing.T) {
	s := newTestServer(t)
	m := newMachine(t, "box")
	m.login(s, "anton@example.com")
	for k, v := range m.env {
		t.Setenv(k, v)
	}
	pr, pw := io.Pipe()
	out := &syncBuf{}
	var errOut bytes.Buffer
	a := &app{stdin: pr, out: out, errOut: &errOut, mode: ui.Mode{Interactive: true, Styled: true},
		programOpts: []tea.ProgramOption{tea.WithWindowSize(80, 24)}}
	defer a.close()
	go func() {
		// Enter once the words are on screen.
		for !strings.Contains(out.String(), "24.") {
			time.Sleep(5 * time.Millisecond)
		}
		pw.Write([]byte("\r"))
	}()
	ui := &mnemonicAsker{wizardSetup: wizardSetup{a: a}, out: out}
	res, err := a.setupFlow(context.Background(), setupMode{}, ui)
	pr.Close()
	if err != nil {
		t.Fatalf("%v\n%q", err, out.String())
	}
	if res.Version != 1 || len(ui.words) != 24 {
		t.Fatalf("setup %+v, %d words", res, len(ui.words))
	}
	words := make([]string, 24)
	for n, w := range ui.words {
		words[n-1] = w
	}
	outside := stripANSI(outsideAlt(out.String())) + errOut.String()
	if !strings.Contains(out.String(), altOn) || shownWord.MatchString(outside) {
		t.Fatalf("words outside the alternate screen:\n%q", outside)
	}
	pairs := func(text string) bool {
		for i := 0; i+1 < len(words); i++ {
			if strings.Contains(text, words[i]+" "+words[i+1]) {
				return true
			}
		}
		return false
	}
	if pairs(outside) {
		t.Fatal("recovery words in the output")
	}
	err = filepath.WalkDir(m.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if pairs(string(b)) || strings.Contains(string(b), strings.Join(words, " ")) {
			t.Errorf("recovery words in %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
