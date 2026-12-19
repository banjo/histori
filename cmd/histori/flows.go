package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/protocol"
	"github.com/banjo/histori/internal/syncclient"
)

// loginUI is how the sign-in flow talks to the user.
type loginUI interface {
	// ShowCode shows where to approve the sign-in. The link and the code
	// must stay on lines of their own, never wrapped or styled.
	ShowCode(device, server, link, code string)
	// Notice reports something worth knowing that is not an error.
	Notice(msg string)
}

// loginResult is a finished sign-in.
type loginResult struct {
	Server, Email, Device string
	// NeedsSetup is true when this machine has no account key yet.
	NeedsSetup bool
}

// loginFlow signs this machine in with a device code: it shows the code,
// opens the browser (unless noBrowser), waits for approval and stores
// the token and the account file.
func (a *app) loginFlow(ctx context.Context, serverArg, device string, noBrowser bool, ui loginUI) (loginResult, error) {
	u, err := a.serverURL(serverArg)
	if err != nil {
		return loginResult{}, err
	}
	if device == "" {
		h, err := a.hostInfo()
		if err != nil {
			return loginResult{}, err
		}
		device = h.Name
	}
	c := &syncclient.Client{BaseURL: u, UserAgent: brand.Name + "/" + version}
	da, err := c.StartDeviceAuth(ctx, device)
	if err != nil {
		return loginResult{}, err
	}
	link := da.VerificationURIComplete
	if link == "" {
		link = da.VerificationURI
	}
	ui.ShowCode(device, u, link, da.UserCode)
	if !noBrowser {
		openBrowser(link)
	}
	res, err := c.PollDeviceToken(ctx, da, a.sleep)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return loginResult{}, errors.New("sign-in canceled")
		}
		return loginResult{}, err
	}
	store, why, err := syncclient.SaveToken(u, res.Token)
	if err != nil {
		return loginResult{}, err
	}
	if store == syncclient.StoreFile && why != syncclient.EnvKeyring+"=file" {
		p, _ := syncclient.CredentialsPath()
		ui.Notice(fmt.Sprintf("%s: no OS keyring (%s); the token is stored in %s (mode 0600)", brand.Name, why, p))
	}
	if err := a.saveAccount(accountState{Server: u, Email: res.Email, Device: res.Device}); err != nil {
		return loginResult{}, err
	}
	_, keyErr := syncclient.LoadKey(u)
	return loginResult{Server: u, Email: res.Email, Device: res.Device, NeedsSetup: keyErr != nil}, nil
}

// plainLogin is the CLI's sign-in text, on stderr.
type plainLogin struct{ w io.Writer }

func (p plainLogin) ShowCode(device, server, link, code string) {
	fmt.Fprintf(p.w, "To sign in %s to %s, open\n\n  %s\n\nand check that it shows the code %s. Waiting for approval (Ctrl-C to cancel)...\n",
		device, server, link, code)
}

func (p plainLogin) Notice(msg string) { fmt.Fprintln(p.w, msg) }

// setupUI is how the key setup flow talks to the user.
type setupUI interface {
	// Ask reads one answer (a confirmation word, the recovery words).
	Ask(prompt string) (string, error)
	// ShowMnemonic shows a new recovery key. The words must not reach
	// anything but the user's screen.
	ShowMnemonic(words []string) error
}

// setupMode picks how this machine gets the account key.
type setupMode struct {
	// Code is a pairing code from `device add`; Recovery types the
	// 24 words; neither creates a new key (first machine).
	Code     string
	Recovery bool
}

// setupResult is a finished key setup.
type setupResult struct {
	Version, Queued int
}

// setupFlow gets the account key onto this machine (new, paired or
// recovered), stores it and re-queues the local sessions under it.
func (a *app) setupFlow(ctx context.Context, mode setupMode, ui setupUI) (setupResult, error) {
	c, u, err := a.client("")
	if err != nil {
		return setupResult{}, err
	}
	if _, err := syncclient.LoadKey(u); err == nil {
		return setupResult{}, fmt.Errorf("this machine is already set up for %s", u)
	}
	keys, err := c.Keys(ctx)
	if err != nil {
		return setupResult{}, err
	}
	var amk crypto.AMK
	var version int
	switch {
	case mode.Code != "":
		if keys.Current == 0 {
			return setupResult{}, fmt.Errorf("the account has no key yet: run `%s setup` without --code first", brand.Name)
		}
		p, err := crypto.ParsePairing(mode.Code)
		if err != nil {
			return setupResult{}, err
		}
		claim, err := c.ClaimPairing(ctx, p.ID())
		if err != nil {
			return setupResult{}, err
		}
		if amk, version, err = p.Unwrap(claim.Nonce, claim.Wrapped); err != nil {
			return setupResult{}, errors.New("the pairing code does not open the offered key; check the code")
		}
		if err := verifyKey(keys, amk, version); err != nil {
			return setupResult{}, err
		}
	case mode.Recovery:
		if keys.Current == 0 {
			return setupResult{}, fmt.Errorf("the account has no key yet: run `%s setup` without --recovery first", brand.Name)
		}
		words, err := ui.Ask("Recovery key (24 words): ")
		if err != nil {
			return setupResult{}, err
		}
		if amk, err = crypto.ParseMnemonic(words); err != nil {
			return setupResult{}, err
		}
		version = keys.Current
		if err := verifyKey(keys, amk, version); err != nil {
			return setupResult{}, err
		}
	default:
		if keys.Current != 0 {
			return setupResult{}, fmt.Errorf("the account key is already set up on another machine: run `%s device add` there and `%s setup --code <code>` here, or `%s setup --recovery`",
				brand.Name, brand.Name, brand.Name)
		}
		if amk, err = crypto.NewAMK(); err != nil {
			return setupResult{}, err
		}
		version = 1
		if err := confirmMnemonic(ui, amk); err != nil {
			return setupResult{}, err
		}
		nonce, check, err := crypto.KeyCheck(crypto.Subkeys(amk, version))
		if err != nil {
			return setupResult{}, err
		}
		err = c.PutKey(ctx, protocol.KeyCheck{Version: version, Nonce: nonce, Check: check})
		if syncclient.IsCode(err, protocol.CodeExists) {
			return setupResult{}, fmt.Errorf("another machine set up the account key meanwhile: use `%s setup --code` or `--recovery`", brand.Name)
		}
		if err != nil {
			return setupResult{}, err
		}
	}
	if _, _, err := syncclient.SaveKey(u, syncclient.AccountKey{Version: version, Key: amk[:]}); err != nil {
		return setupResult{}, err
	}
	n, err := a.rekey(ctx)
	if err != nil {
		return setupResult{}, err
	}
	return setupResult{Version: version, Queued: n}, nil
}

// confirmMnemonic shows the recovery key and asks for two of its words.
func confirmMnemonic(ui setupUI, amk crypto.AMK) error {
	words := strings.Fields(crypto.Mnemonic(amk))
	if err := ui.ShowMnemonic(words); err != nil {
		return err
	}
	first, _ := rand.Int(rand.Reader, big.NewInt(12))
	second, _ := rand.Int(rand.Reader, big.NewInt(12))
	for _, i := range []int{int(first.Int64()), 12 + int(second.Int64())} {
		w, err := ui.Ask(fmt.Sprintf("To confirm, type word #%d: ", i+1))
		if err != nil {
			return err
		}
		if !strings.EqualFold(w, words[i]) {
			return fmt.Errorf("word #%d does not match; nothing was saved, run `%s setup` again", i+1, brand.Name)
		}
	}
	return nil
}

// plainSetup is the CLI's setup text: the words on out, prompts through
// readLine.
type plainSetup struct {
	a   *app
	out io.Writer
}

func (p plainSetup) Ask(prompt string) (string, error) { return p.a.readLine(prompt) }

func (p plainSetup) ShowMnemonic(words []string) error {
	out := p.out
	fmt.Fprintln(out, "Your recovery key (write it down and keep it safe; it is shown once):")
	fmt.Fprintln(out)
	for i := 0; i < len(words); i += 6 {
		for j := i; j < i+6; j++ {
			fmt.Fprintf(out, "%2d. %-10s", j+1, words[j])
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintln(out)
	return nil
}
