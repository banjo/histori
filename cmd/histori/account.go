package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mdp/qrterminal/v3"
	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/protocol"
	"github.com/banjo/histori/internal/syncclient"
)

// accountKeys returns the subkeys of the stored account key, if this
// machine is set up for sync.
func (a *app) accountKeys() (crypto.Keys, string, bool, error) {
	u, err := a.serverURL("")
	if err != nil {
		return crypto.Keys{}, "", false, nil // no server configured: local only
	}
	k, err := syncclient.LoadKey(u)
	if errors.Is(err, syncclient.ErrNoCredential) {
		return crypto.Keys{}, u, false, nil
	}
	if err != nil {
		return crypto.Keys{}, u, false, err
	}
	amk, err := crypto.AMKFromBytes(k.Key)
	if err != nil {
		return crypto.Keys{}, u, false, err
	}
	return crypto.Subkeys(amk, k.Version), u, true, nil
}

// accountIDKey returns the record ID key derived from the account key,
// once `histori setup` has run.
func (a *app) accountIDKey(context.Context) ([]byte, bool, error) {
	k, _, ok, err := a.accountKeys()
	if err != nil || !ok {
		return nil, false, err
	}
	return k.ID, true, nil
}

// readLine reads one line from the CLI's stdin.
func (a *app) readLine(prompt string) (string, error) {
	fmt.Fprint(a.errOut, prompt)
	if a.lines == nil {
		a.lines = bufio.NewReader(a.stdin)
	}
	s, err := a.lines.ReadString('\n')
	if err != nil && (s == "" || !errors.Is(err, io.EOF)) {
		if errors.Is(err, io.EOF) {
			return "", errors.New("no input (stdin closed)")
		}
		return "", err
	}
	return strings.TrimSpace(s), nil
}

func setupCmd(a *app) *cobra.Command {
	var code string
	var recovery bool
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Set up end-to-end encryption on this machine",
		Long: `Set up the account key that encrypts everything this machine syncs.

On the first machine, ` + brand.Name + ` setup creates the key and shows it as a 24-word
recovery key: write it down, it is the only way back if you lose all your
machines (the server cannot read or reset your data).

On every other machine, run "` + brand.Name + ` device add" on one that is set up and then
"` + brand.Name + ` setup --code <code>" here, or "` + brand.Name + ` setup --recovery" to type the
24 words.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			res, err := a.setupFlow(ctx, setupMode{Code: code, Recovery: recovery}, plainSetup{a: a, out: cmd.OutOrStdout()})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "end-to-end encryption is set up (key version %d); %d local sessions queued for sync\n", res.Version, res.Queued)
			a.pushHint(cmd.OutOrStdout())
			a.offerService(ctx, cmd.OutOrStdout())
			return nil
		},
	}
	cmd.Flags().StringVar(&code, "code", "", "pairing code from `"+brand.Name+" device add` on a set-up machine")
	cmd.Flags().BoolVar(&recovery, "recovery", false, "type the 24-word recovery key")
	cmd.MarkFlagsMutuallyExclusive("code", "recovery")
	return cmd
}

// verifyKey checks a recovered or paired key against the server's key
// check before anything is written with it.
func verifyKey(keys protocol.KeysResponse, amk crypto.AMK, version int) error {
	if version != keys.Current {
		return fmt.Errorf("the key is version %d but the account is on version %d; %w", version, keys.Current, crypto.ErrKeyMismatch)
	}
	for _, k := range keys.Keys {
		if k.Version == version {
			return crypto.VerifyKeyCheck(crypto.Subkeys(amk, version), k.Nonce, k.Check)
		}
	}
	return fmt.Errorf("the server has no key check for version %d", version)
}

// rekey switches the index to the account's record ID key and re-queues
// this host's sessions so every record is sealed and keyed with it.
func (a *app) rekey(ctx context.Context) (int, error) {
	idx, err := a.index(ctx)
	if err != nil {
		return 0, err
	}
	key, _, err := a.accountIDKey(ctx)
	if err != nil {
		return 0, err
	}
	idx.SetIDKey(key)
	h, err := a.hostInfo()
	if err != nil {
		return 0, err
	}
	return idx.ReemitOwn(ctx, h.ID)
}

func deviceCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "device", Short: "Add machines to your account"}
	var noQR bool
	add := &cobra.Command{
		Use:   "add",
		Short: "Show a one-time code that gives another machine the account key",
		Long: `Offer the account key to another machine. Sign that machine in with
"` + brand.Name + ` login", then run "` + brand.Name + ` setup --code <code>" there within ten
minutes. The code works once; the server only ever sees the key wrapped
under it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c, u, err := a.client("")
			if err != nil {
				return err
			}
			k, err := syncclient.LoadKey(u)
			if err != nil {
				return fmt.Errorf("this machine has no account key: run `%s setup` first", brand.Name)
			}
			amk, err := crypto.AMKFromBytes(k.Key)
			if err != nil {
				return err
			}
			p, err := crypto.NewPairing()
			if err != nil {
				return err
			}
			nonce, wrapped, err := p.Wrap(amk, k.Version)
			if err != nil {
				return err
			}
			res, err := c.CreatePairing(ctx, protocol.PairingRequest{ID: p.ID(), Nonce: nonce, Wrapped: wrapped})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "On the new machine (after `%s login`), run:\n\n  %s setup --code %s\n\n", brand.Name, brand.Name, p.Code())
			if !noQR {
				qrterminal.GenerateWithConfig(p.Code(), qrterminal.Config{Level: qrterminal.M, Writer: out,
					HalfBlocks: true, BlackChar: qrterminal.BLACK_BLACK, WhiteChar: qrterminal.WHITE_WHITE,
					BlackWhiteChar: qrterminal.BLACK_WHITE, WhiteBlackChar: qrterminal.WHITE_BLACK, QuietZone: 1})
			}
			fmt.Fprintf(out, "The code works once and expires at %s.\n", res.ExpiresAt.Local().Format(time.TimeOnly))
			return nil
		},
	}
	add.Flags().BoolVar(&noQR, "no-qr", false, "do not print a QR code")
	cmd.AddCommand(add)
	return cmd
}
