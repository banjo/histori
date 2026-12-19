package hermes

import (
	"context"
	"fmt"
	"strings"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/model"
)

var _ adapter.Target = (*Adapter)(nil)

// Probe implements adapter.Target: override, else hermes on PATH, else
// ~/.local/bin/hermes. Hermes has no import histori can use, so Layout
// stays empty.
func (a *Adapter) Probe(ctx context.Context, r adapter.Runner, override string) (adapter.TargetInfo, error) {
	path, name, err := adapter.FindBinary("hermes", override, adapter.HomeFallback(".local/bin/hermes"))
	if err != nil {
		looked := override
		if looked == "" {
			looked = "hermes on PATH and ~/.local/bin/hermes"
		}
		return adapter.TargetInfo{}, fmt.Errorf("hermes %w (looked for %s)", adapter.ErrNoBinary, looked)
	}
	info := adapter.TargetInfo{Path: path, Name: name}
	if out, _, err := r.Run(ctx, adapter.Command{Path: path, Name: name, Args: []string{"--version"}}); err == nil {
		info.Version = strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	}
	return info, nil
}

// LaunchNative implements adapter.Target: `hermes [-p profile] --resume
// <id>`. A configured home is passed as HERMES_HOME so Hermes opens the
// store histori read.
func (a *Adapter) LaunchNative(info adapter.TargetInfo, s model.Session, o adapter.LaunchOptions) (adapter.Command, error) {
	var args []string
	if s.Profile != "" && s.Profile != model.DefaultProfile {
		args = append(args, "-p", s.Profile)
	}
	args = append(args, "--resume", s.NativeID)
	c := adapter.Command{Path: info.Path, Name: info.Name, Args: args, Dir: o.Dir}
	if a.cfg.Home != "" {
		c.Env = []string{"HERMES_HOME=" + a.cfg.home()}
	}
	return c, nil
}
