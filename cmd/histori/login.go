package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/syncclient"
)

// accountFile remembers which server this machine signed in to.
const accountFile = "account.json"

type accountState struct {
	Server string `json:"server"`
	Email  string `json:"email"`
	Device string `json:"device"`
}

func (a *app) loadAccount() (accountState, bool, error) {
	dir, err := a.dataDir()
	if err != nil {
		return accountState{}, false, err
	}
	b, err := os.ReadFile(filepath.Join(dir, accountFile))
	if errors.Is(err, fs.ErrNotExist) {
		return accountState{}, false, nil
	}
	if err != nil {
		return accountState{}, false, err
	}
	var s accountState
	if err := json.Unmarshal(b, &s); err != nil {
		return accountState{}, false, fmt.Errorf("%s: %w", accountFile, err)
	}
	return s, s.Server != "", nil
}

func (a *app) saveAccount(s accountState) error {
	dir, err := a.dataDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(filepath.Join(dir, accountFile), append(b, '\n'), 0o600)
}

// serverURL picks the server: the argument, else $HISTORI_SERVER_URL or
// [server] url, else the one this machine signed in to.
func (a *app) serverURL(arg string) (string, error) {
	u := arg
	if u == "" {
		cfg, err := a.config()
		if err != nil {
			return "", err
		}
		u = cfg.ServerURL()
	}
	if u == "" {
		s, ok, err := a.loadAccount()
		if err != nil {
			return "", err
		}
		if ok {
			u = s.Server
		}
	}
	if u == "" {
		return "", fmt.Errorf("no server: give its URL, set %s or [server] url in the config", brand.Env("SERVER_URL"))
	}
	return syncclient.NormalizeURL(u)
}

// client returns a client for the server with the stored device token.
func (a *app) client(arg string) (*syncclient.Client, string, error) {
	u, err := a.serverURL(arg)
	if err != nil {
		return nil, "", err
	}
	tok, err := syncclient.LoadToken(u)
	if err != nil {
		return nil, u, fmt.Errorf("not signed in to %s; run `%s login %s`", u, brand.Name, u)
	}
	return &syncclient.Client{BaseURL: u, Token: tok, UserAgent: brand.Name + "/" + version}, u, nil
}

func loginCmd(a *app) *cobra.Command {
	var device string
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login [server-url]",
		Short: "Sign this machine in to a sync server",
		Long: `Sign this machine in with a device code: ` + brand.Name + ` login shows a short code
and a link; approve the sign-in in the browser with your passkey and this
machine gets its own token, stored in the OS keyring (or a 0600 file in the
config directory without one, or with ` + brand.Env("KEYRING") + `=file).
Then run "` + brand.Name + ` setup" (first machine) or "` + brand.Name + ` setup --code" (others).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := a.serverURL(firstArg(args))
			if err != nil {
				return err
			}
			if device == "" {
				h, err := a.hostInfo()
				if err != nil {
					return err
				}
				device = h.Name
			}
			ctx := cmd.Context()
			c := &syncclient.Client{BaseURL: u, UserAgent: brand.Name + "/" + version}
			da, err := c.StartDeviceAuth(ctx, device)
			if err != nil {
				return err
			}
			link := da.VerificationURIComplete
			if link == "" {
				link = da.VerificationURI
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "To sign in %s to %s, open\n\n  %s\n\nand check that it shows the code %s. Waiting for approval (Ctrl-C to cancel)...\n",
				device, u, link, da.UserCode)
			if !noBrowser {
				openBrowser(link)
			}
			res, err := c.PollDeviceToken(ctx, da, a.sleep)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return errors.New("sign-in canceled")
				}
				return err
			}
			store, why, err := syncclient.SaveToken(u, res.Token)
			if err != nil {
				return err
			}
			if store == syncclient.StoreFile && why != syncclient.EnvKeyring+"=file" {
				p, _ := syncclient.CredentialsPath()
				fmt.Fprintf(cmd.ErrOrStderr(), "%s: no OS keyring (%s); the token is stored in %s (mode 0600)\n", brand.Name, why, p)
			}
			if err := a.saveAccount(accountState{Server: u, Email: res.Email, Device: res.Device}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "signed in to %s as %s (device %s)\n", u, res.Email, res.Device)
			if _, err := syncclient.LoadKey(u); err != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "next: %s setup (first machine) or %s setup --code <code> (from `%s device add` on another machine)\n",
					brand.Name, brand.Name, brand.Name)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&device, "device", "", "this machine's name (default: the host name)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "only print the link, do not open a browser")
	return cmd
}

func logoutCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Revoke this machine's token and forget its secrets",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, u, err := a.client("")
			if err != nil {
				return err
			}
			if err := c.RevokeSelf(cmd.Context()); err != nil && !syncclient.IsCode(err, "unauthorized") {
				return err
			}
			if err := syncclient.DeleteToken(u); err != nil {
				return err
			}
			if err := syncclient.DeleteKey(u); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "signed out of %s; the local index is kept\n", u)
			return nil
		},
	}
}

func devicesCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "devices",
		Short: "List the machines signed in to your account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := a.client("")
			if err != nil {
				return err
			}
			ds, err := c.Devices(cmd.Context())
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			for _, d := range ds {
				cur := ""
				if d.Current {
					cur = "(this machine)"
				}
				used := "-"
				if d.LastUsedAt != nil {
					used = d.LastUsedAt.Local().Format(time.DateTime)
				}
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", d.ID, d.Device, used, cur)
			}
			return tw.Flush()
		},
	}
}

func firstArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

// openBrowser opens u in the default browser, best effort.
func openBrowser(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return
		}
		cmd = exec.Command("xdg-open", u)
	}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}
