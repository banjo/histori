package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/server"
)

// serverEnv reads a HISTORI_SERVER_* variable.
func serverEnv(name, def string) string {
	if v := os.Getenv(brand.Env("SERVER_" + name)); v != "" {
		return v
	}
	return def
}

// serverConfig builds the server config from the environment; flags
// override where given.
func serverConfig(dataDir string, log io.Writer) (server.Config, error) {
	cfg := server.Config{
		DataDir:   serverEnv("DATA", dataDir),
		PublicURL: serverEnv("PUBLIC_URL", ""),
		RPID:      serverEnv("RP_ID", ""),
		Logger:    slog.New(slog.NewJSONHandler(log, nil)),
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "/data"
	}
	if cfg.RPID == "" && cfg.PublicURL != "" {
		if h, _, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(cfg.PublicURL, "https://"), "http://")); err == nil {
			cfg.RPID = h
		} else {
			cfg.RPID = strings.Trim(strings.TrimPrefix(strings.TrimPrefix(cfg.PublicURL, "https://"), "http://"), "/")
		}
	}
	var err error
	if cfg.Signup, err = server.ParseSignupMode(serverEnv("SIGNUP", "")); err != nil {
		return cfg, err
	}
	if v := serverEnv("MAX_BYTES", ""); v != "" {
		if cfg.MaxBytes, err = strconv.ParseInt(v, 10, 64); err != nil || cfg.MaxBytes <= 0 {
			return cfg, fmt.Errorf("%s: want a positive byte count", brand.Env("SERVER_MAX_BYTES"))
		}
	}
	if cfg.TrustedProxies, err = server.ParseProxies(serverEnv("TRUSTED_PROXIES", "")); err != nil {
		return cfg, err
	}
	if v := serverEnv("EXTRA_ORIGINS", ""); v != "" {
		cfg.ExtraOrigins = strings.Split(v, ",")
	}
	cfg.CookieInsecure = strings.HasPrefix(cfg.PublicURL, "http://")
	return cfg, nil
}

func serveCmd(a *app) *cobra.Command {
	var addr, dataDir string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the sync server",
		Long: `Run the sync server. It stores only ciphertext; configure it with
` + brand.Env("SERVER_ADDR") + ` (default :8080), ` + brand.Env("SERVER_DATA") + ` (default /data),
` + brand.Env("SERVER_PUBLIC_URL") + `, ` + brand.Env("SERVER_RP_ID") + ` (default: the public URL's host),
` + brand.Env("SERVER_SIGNUP") + ` (invite|open|closed, default invite), ` + brand.Env("SERVER_MAX_BYTES") + `,
` + brand.Env("SERVER_TRUSTED_PROXIES") + ` and ` + brand.Env("SERVER_EXTRA_ORIGINS") + `.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := serverConfig(dataDir, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			if cfg.RPID == "" {
				cfg.Logger.Warn("passkeys are off: set " + brand.Env("SERVER_PUBLIC_URL"))
			}
			srv, err := server.New(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer srv.Close()
			return srv.ListenAndServe(cmd.Context(), serverEnv("ADDR", addr), 10*time.Second, func(a net.Addr) {
				cfg.Logger.Info("listening", "addr", a.String(), "public_url", cfg.PublicURL, "signup", cfg.Signup)
			})
		},
	}
	cmd.PersistentFlags().StringVar(&dataDir, "data", "", "data directory (default $"+brand.Env("SERVER_DATA")+" or /data)")
	cmd.Flags().StringVar(&addr, "addr", ":8080", "listen address")
	cmd.AddCommand(serveUserCmd(&dataDir), serveInviteCmd(&dataDir))
	return cmd
}

func openServerStore(ctx context.Context, dataDir string) (*server.Store, error) {
	dir := serverEnv("DATA", dataDir)
	if dir == "" {
		dir = "/data"
	}
	return server.OpenData(ctx, dir)
}

func inviteURL(code string) string {
	if u := strings.TrimRight(serverEnv("PUBLIC_URL", ""), "/"); u != "" {
		return u + "/signup?invite=" + code
	}
	return code
}

func serveUserCmd(dataDir *string) *cobra.Command {
	cmd := &cobra.Command{Use: "user", Short: "Manage server accounts"}
	cmd.AddCommand(&cobra.Command{
		Use:   "add <email>",
		Short: "Create an account and print its sign-up link (register a passkey there)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openServerStore(cmd.Context(), *dataDir)
			if err != nil {
				return err
			}
			defer st.Close()
			u, err := st.AddUser(cmd.Context(), args[0])
			if errors.Is(err, server.ErrExists) {
				u, err = st.UserByEmail(cmd.Context(), args[0])
			}
			if err != nil {
				return err
			}
			code, inv, err := st.CreateInvite(cmd.Context(), u.Email, "user add", 0)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "user %s (id %d)\nregister a passkey within %s:\n  %s\n", u.Email, u.ID,
				time.Until(inv.ExpiresAt).Round(time.Hour), inviteURL(code))
			return nil
		},
	}, &cobra.Command{
		Use:   "list",
		Short: "List accounts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openServerStore(cmd.Context(), *dataDir)
			if err != nil {
				return err
			}
			defer st.Close()
			us, err := st.Users(cmd.Context())
			if err != nil {
				return err
			}
			for _, u := range us {
				fmt.Fprintf(cmd.OutOrStdout(), "%d\t%s\t%s\n", u.ID, u.Email, u.CreatedAt.Format(time.DateOnly))
			}
			return nil
		},
	})
	return cmd
}

func serveInviteCmd(dataDir *string) *cobra.Command {
	var email, note string
	var ttl time.Duration
	cmd := &cobra.Command{Use: "invite", Short: "Manage sign-up invites"}
	create := &cobra.Command{
		Use:   "create",
		Short: "Create an invite code",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openServerStore(cmd.Context(), *dataDir)
			if err != nil {
				return err
			}
			defer st.Close()
			code, _, err := st.CreateInvite(cmd.Context(), email, note, ttl)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), inviteURL(code))
			return nil
		},
	}
	create.Flags().StringVar(&email, "email", "", "only this address may use the invite")
	create.Flags().StringVar(&note, "note", "", "a note for yourself")
	create.Flags().DurationVar(&ttl, "ttl", server.DefaultInviteTTL, "validity")
	cmd.AddCommand(create)
	return cmd
}
