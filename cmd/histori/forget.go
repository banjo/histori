package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/syncclient"
)

func forgetCmd(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "forget <uid-or-prefix>",
		Short: "Delete a session from the index everywhere, and keep it out",
		Long: `Delete a session from this machine's index and remember its ID so that
re-ingesting the source does not bring it back. With sync set up, a
tombstone goes to the server: it deletes the session's records there, and
every other machine deletes its copy on the next sync. The harness's own
database is never touched.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			idx, err := a.index(ctx)
			if err != nil {
				return err
			}
			uid, err := idx.Resolve(ctx, args[0])
			if err != nil {
				return err
			}
			s, err := idx.Session(ctx, uid)
			if err != nil {
				return err
			}
			if !yes {
				ans, err := a.readLine(fmt.Sprintf("Forget %q (%s, %d messages) on every machine? [y/N] ", s.Title, uid, s.MessageCount))
				if err != nil {
					return err
				}
				if !strings.EqualFold(ans, "y") && !strings.EqualFold(ans, "yes") {
					return fmt.Errorf("not forgotten")
				}
			}
			if err := idx.Forget(ctx, uid, true); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "forgot %s\n", uid)
			eng, ok, err := a.syncEngine(ctx)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			if err := eng.Push(ctx, new(syncclient.Stats)); err != nil {
				fmt.Fprintf(a.errOut, "%s: the tombstone is queued; `%s sync` will send it (%v)\n", brand.Name, brand.Name, err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	return cmd
}
