// Package servicetest has a fake systemd/launchd for tests: it records
// every command and keeps just enough state (active, loaded, linger) for
// install, status and uninstall to behave as they would for real.
package servicetest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Fake implements service.Runner without running anything.
type Fake struct {
	mu sync.Mutex
	// Calls lists every command as one space-joined string.
	Calls []string
	// Active is the systemd unit state; Loaded the launchd agent state.
	Active, Loaded bool
	// Linger is loginctl's Linger property.
	Linger bool
	// NoSystemd makes every systemctl call fail like it does without a
	// user bus.
	NoSystemd bool
	// NoBootstrap makes `launchctl bootstrap` fail like on old macOS.
	NoBootstrap bool
	// Fail makes calls starting with a key fail with the value as output.
	Fail map[string]string
}

var errExit = errors.New("exit status 1")

// Reset forgets the recorded calls.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = nil
}

// Called returns the recorded calls.
func (f *Fake) Called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Calls...)
}

// Output implements service.Runner.
func (f *Fake) Output(_ context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.Calls = append(f.Calls, call)
	for prefix, out := range f.Fail {
		if strings.HasPrefix(call, prefix) {
			return out, errExit
		}
	}
	switch name {
	case "systemctl":
		if f.NoSystemd {
			return "Failed to connect to bus: No medium found", errExit
		}
		return f.systemctl(args)
	case "loginctl":
		if len(args) > 0 && args[0] == "enable-linger" {
			f.Linger = true
			return "", nil
		}
		if f.Linger {
			return "yes\n", nil
		}
		return "no\n", nil
	case "launchctl":
		return f.launchctl(args)
	}
	return "", fmt.Errorf("servicetest: unexpected command %q", call)
}

func (f *Fake) systemctl(args []string) (string, error) {
	if len(args) < 2 || args[0] != "--user" {
		return "", fmt.Errorf("servicetest: systemctl without --user: %v", args)
	}
	verb, rest := args[1], args[2:]
	now := len(rest) > 0 && rest[0] == "--now"
	switch verb {
	case "show-environment", "daemon-reload":
	case "is-active":
		if f.Active {
			return "active\n", nil
		}
		return "inactive\n", errExit
	case "enable":
		if now {
			f.Active = true
		}
	case "disable":
		if now {
			f.Active = false
		}
	case "start", "restart":
		f.Active = true
	case "stop":
		f.Active = false
	default:
		return "", fmt.Errorf("servicetest: unexpected systemctl %s", verb)
	}
	return "", nil
}

func (f *Fake) launchctl(args []string) (string, error) {
	if len(args) == 0 {
		return "", errExit
	}
	switch args[0] {
	case "print":
		if !f.Loaded {
			return "Could not find service", errExit
		}
		return "app.histori.watch = {\n\tactive count = 1\n\tstate = running\n}\n", nil
	case "bootstrap":
		if f.NoBootstrap {
			return "Unrecognized subcommand: bootstrap", errExit
		}
		f.Loaded = true
	case "load":
		f.Loaded = true
	case "bootout":
		if f.NoBootstrap {
			return "Unrecognized subcommand: bootout", errExit
		}
		f.Loaded = false
	case "unload":
		f.Loaded = false
	case "kickstart":
	default:
		return "", fmt.Errorf("servicetest: unexpected launchctl %s", args[0])
	}
	return "", nil
}

// Stream implements service.Runner: it records the call and writes it.
func (f *Fake) Stream(_ context.Context, w io.Writer, name string, args ...string) error {
	f.mu.Lock()
	call := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.Calls = append(f.Calls, call)
	f.mu.Unlock()
	_, err := fmt.Fprintln(w, "fake logs:", call)
	return err
}
