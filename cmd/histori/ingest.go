package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func ingestCmd(a *app) *cobra.Command {
	var only []string
	var rebuild bool
	cmd := &cobra.Command{
		Use:   "ingest",
		Short: "Read changed sessions from every enabled source into the index",
		Long: `Read changed sessions from every enabled source into the index.

--rebuild re-reads every session in full and re-applies the current tool
policy: stored content that changes (e.g. a tool now dropped or clipped
smaller) is rewritten and synced, and the full-text index follows the
current index_input / index_output settings. Without it, policy changes
apply to sessions as they are next read.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			eng, err := a.engine(cmd.Context())
			if err != nil {
				return err
			}
			if rebuild {
				if err := eng.Index.ResetIngestState(cmd.Context()); err != nil {
					return err
				}
			}
			st, err := eng.Run(cmd.Context(), only)
			fmt.Fprintln(a.out, st)
			if err != nil || !rebuild {
				return err
			}
			n, err := eng.Index.RefreshFTS(cmd.Context())
			if n > 0 {
				fmt.Fprintf(a.out, "%d messages re-indexed\n", n)
			}
			if err != nil {
				return err
			}
			return eng.Index.Compact(cmd.Context())
		},
	}
	cmd.Flags().StringSliceVar(&only, "only", nil, "only these adapters (hermes, opencode)")
	cmd.Flags().BoolVar(&rebuild, "rebuild", false, "re-read every session and re-apply the tool policy")
	return cmd
}

func configCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Inspect configuration"}
	cmd.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Print the effective configuration, including adapter defaults",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			fmt.Fprint(a.out, cfg.Describe(a.adapters))
			if h, err := a.hostInfo(); err == nil {
				fmt.Fprintf(a.out, "\n# host: %s (%s)\n", h.Name, h.ID)
			}
			return nil
		},
	})
	return cmd
}
