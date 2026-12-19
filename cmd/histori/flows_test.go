package main

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// scriptedSetup answers the setup flow like a user: it reads the words
// it was shown and types the ones asked for.
type scriptedSetup struct {
	words []string
	asked []string
}

func (s *scriptedSetup) ShowMnemonic(words []string) error {
	s.words = append([]string(nil), words...)
	return nil
}

var wordNum = regexp.MustCompile(`word #(\d+)`)

func (s *scriptedSetup) Ask(prompt string) (string, error) {
	s.asked = append(s.asked, prompt)
	m := wordNum.FindStringSubmatch(prompt)
	if m == nil {
		return "", fmt.Errorf("unexpected prompt %q", prompt)
	}
	n, _ := strconv.Atoi(m[1])
	return s.words[n-1], nil
}

type recordedLogin struct{ link, code string }

func (r *recordedLogin) ShowCode(_, _, link, code string) { r.link, r.code = link, code }
func (r *recordedLogin) Notice(string)                    {}

// TestSetupFlowUI runs the login and setup flows through their UI
// interfaces: the code goes to ShowCode, the recovery words only to
// ShowMnemonic, and nothing reaches the app's streams.
func TestSetupFlowUI(t *testing.T) {
	s := newTestServer(t)
	m := newMachine(t, "box")
	for k, v := range m.env {
		t.Setenv(k, v)
	}
	var out, errOut bytes.Buffer
	a := &app{stdin: strings.NewReader(""), out: &out, errOut: &errOut, sleep: func(ctx context.Context, _ time.Duration) error {
		time.Sleep(10 * time.Millisecond)
		return ctx.Err()
	}}
	defer a.close()
	ctx := context.Background()

	done := make(chan struct{})
	go func() { defer close(done); s.approveNext("anton@example.com") }()
	lui := &recordedLogin{}
	res, err := a.loginFlow(ctx, s.ts.URL, "box", true, lui)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if lui.link == "" || lui.code == "" || !res.NeedsSetup || res.Device != "box" {
		t.Fatalf("login: %+v %+v", res, lui)
	}

	sui := &scriptedSetup{}
	sr, err := a.setupFlow(ctx, setupMode{}, sui)
	if err != nil {
		t.Fatal(err)
	}
	if len(sui.words) != 24 || len(sui.asked) != 2 || sr.Version != 1 {
		t.Fatalf("setup: %+v words %d asked %v", sr, len(sui.words), sui.asked)
	}
	for _, w := range sui.words {
		if strings.Contains(out.String(), w) || strings.Contains(errOut.String(), w) {
			t.Fatalf("a recovery word reached the output: %q %q", out.String(), errOut.String())
		}
	}
	if _, err := a.setupFlow(ctx, setupMode{}, sui); err == nil || !strings.Contains(err.Error(), "already set up") {
		t.Fatalf("second setup: %v", err)
	}
}
