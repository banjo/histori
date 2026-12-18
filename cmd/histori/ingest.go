package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func ingestCmd(a *app) *cobra.Command {
	var only []string
	cmd := &cobra.Command{
		Use:   "ingest",
		Short: "Read changed sessions from every enabled source into the index",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			eng, err := a.engine(cmd.Context())
			if err != nil {
				return err
			}
			st, err := eng.Run(cmd.Context(), only)
			fmt.Fprintln(a.out, st)
			return err
		},
	}
	cmd.Flags().StringSliceVar(&only, "only", nil, "only these adapters (hermes, opencode)")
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
