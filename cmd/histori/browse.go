package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/tui/browse"
	"github.com/banjo/histori/internal/tui/devicesview"
	"github.com/banjo/histori/internal/tui/tagsview"
)

func browseCmd(a *app) *cobra.Command {
	var ff filterFlags
	var print bool
	cmd := &cobra.Command{
		Use:   "browse [terms...]",
		Short: "Search and read sessions in a full-screen browser",
		Long: `Open a full-screen browser: type to search (full text, as ` + "`" + brand.Name + ` search` + "`" + `;
an empty query lists recent sessions), move through the results with a
preview of each, filter by tag, harness, platform or host, open a
transcript, copy its UID or edit its tags. Needs a terminal; in scripts
use ` + "`" + brand.Name + ` search` + "`" + ` or ` + "`" + brand.Name + ` list` + "`" + `.

--print draws the browser on stderr and prints the chosen session's UID
on stdout, for ` + "`" + brand.Name + ` show "$(` + brand.Name + ` browse --print)"` + "`" + `; it exits 1 with
nothing on stdout when the browser is left without choosing.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := ff.filter(time.Now())
			if err != nil {
				return err
			}
			o := browse.Options{Query: strings.Join(args, " "), Filter: f, Print: print, Back: "quit"}
			if print {
				if !stdinTTY(a.stdin) || !a.mode.ErrStyled || a.mode.Accessible {
					return &exitError{code: 2, msg: fmt.Sprintf("browse --print needs a terminal on stdin and stderr; use `%s search --json` in scripts", brand.Name)}
				}
				uid, _, err := a.browse(cmd.Context(), o, a.errOut)
				if err != nil {
					return err
				}
				if uid == "" {
					return &exitError{code: 1} // nothing chosen; stdout stays empty
				}
				fmt.Fprintln(a.out, uid)
				return nil
			}
			if !a.mode.Interactive || !a.mode.Styled || a.mode.Accessible {
				return &exitError{code: 2, msg: fmt.Sprintf("browse needs a terminal; use `%s search` or `%s list` in scripts", brand.Name, brand.Name)}
			}
			_, _, err = a.browse(cmd.Context(), o, a.out)
			return err
		},
	}
	ff.registerTags(cmd)
	ff.registerSource(cmd)
	ff.registerPlace(cmd)
	cmd.Flags().StringVar(&ff.since, "since", "", usageSince)
	cmd.Flags().BoolVar(&ff.all, "all", false, "include cron and empty sessions")
	cmd.Flags().BoolVar(&print, "print", false, "print the chosen session's UID (the browser draws on stderr)")
	return cmd
}

// browse runs the session browser on w; it returns the chosen UID (print
// mode) and whether the user quit rather than went back.
func (a *app) browse(ctx context.Context, o browse.Options, w io.Writer) (uid string, quit bool, err error) {
	o.Backend, o.Theme, o.Context = newTUIBackend(a), a.theme(), ctx
	m, err := a.runProgramOn(ctx, browse.New(o), w)
	if err != nil {
		return "", false, err
	}
	bm, ok := m.(browse.Model)
	if !ok {
		return "", true, nil
	}
	return bm.Chosen(), bm.Quit() || ctx.Err() != nil, nil
}

// tagsView shows the tags; Enter browses the chosen tag.
func (a *app) tagsView(ctx context.Context) (quit bool, err error) {
	for {
		m, err := a.runProgram(ctx, tagsview.New(tagsview.Options{Backend: newTUIBackend(a), Theme: a.theme(), Context: ctx}))
		if err != nil {
			return false, err
		}
		tm, ok := m.(tagsview.Model)
		if !ok || tm.Quit() || ctx.Err() != nil {
			return true, nil
		}
		if tm.Chosen() == "" {
			return false, nil
		}
		_, quit, err := a.browse(ctx, browse.Options{Filter: index.Filter{Tags: []string{tm.Chosen()}}, ListFocus: true}, a.out)
		if err != nil || quit {
			return quit, err
		}
	}
}

// devicesView lists the account's devices.
func (a *app) devicesView(ctx context.Context) (quit bool, err error) {
	m, err := a.runProgram(ctx, devicesview.New(devicesview.Options{Backend: newTUIBackend(a), Theme: a.theme(), Context: ctx}))
	if err != nil {
		return false, err
	}
	dm, ok := m.(devicesview.Model)
	return !ok || dm.Quit() || ctx.Err() != nil, nil
}
