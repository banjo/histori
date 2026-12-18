package main

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/policy"
)

// ToolRow is one line of `histori tools`.
type ToolRow struct {
	Harness string `json:"harness"`
	Name    string `json:"name"`
	Calls   int64  `json:"calls"`
	// Bytes as stored in the index, i.e. after redaction and the policy.
	InputBytes  int64  `json:"input_bytes"`
	OutputBytes int64  `json:"output_bytes"`
	Input       string `json:"input_policy"`
	Output      string `json:"output_policy"`
	IndexInput  bool   `json:"index_input"`
	IndexOutput bool   `json:"index_output"`
	// Source is built-in, user, user+built-in or default; Pattern is the
	// matching entry's glob (empty for default).
	Source    string `json:"source"`
	Pattern   string `json:"pattern,omitempty"`
	Unmatched bool   `json:"unmatched,omitempty"`
}

func toolsCmd(a *app) *cobra.Command {
	var harness string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "tools",
		Short: "List the tools seen in the index with their sizes and effective storage policy",
		Long: `List every tool name seen in the local index per harness, with its call
count, stored input/output bytes (after redaction and policy) and the
storage policy that applies to it: a built-in entry, your config, or
[tools.default] when no entry matches ("unmatched"). Run it on each
machine to check that the defaults fit the tools your harness versions
actually use.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			cfg, err := a.config()
			if err != nil {
				return err
			}
			idx, err := a.index(ctx)
			if err != nil {
				return err
			}
			scope, args := "1", []any(nil)
			if harness != "" {
				scope, args = "session_uid IN (SELECT uid FROM sessions WHERE harness = ?)", []any{harness}
			}
			usage, err := idx.ToolUsage(ctx, scope, args)
			if err != nil {
				return err
			}
			rows := toolRows(usage, func(h string) *policy.Policy { return cfg.Policy(h) })
			if asJSON {
				if rows == nil {
					rows = []ToolRow{}
				}
				return writeJSON(a.out, rows)
			}
			tw := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "HARNESS\tTOOL\tCALLS\tINPUT\tOUTPUT\tINPUT POLICY\tOUTPUT POLICY\tRULE")
			for _, r := range rows {
				rule := r.Source
				if r.Pattern != "" {
					rule += " (" + r.Pattern + ")"
				}
				if r.Unmatched {
					rule = "(unmatched: falls back to default)"
				}
				in, out := r.Input, r.Output
				if r.IndexOutput {
					out += " +fts"
				}
				if !r.IndexInput {
					in += " -fts"
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", r.Harness, r.Name, r.Calls, humanBytes(r.InputBytes),
					humanBytes(r.OutputBytes), in, out, rule)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&harness, "harness", "", "only this harness (opencode, hermes)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// toolRows joins tool usage with each harness's effective policy.
func toolRows(usage []index.ToolUsage, pol func(harness string) *policy.Policy) []ToolRow {
	var out []ToolRow
	for _, u := range usage {
		rule, e := pol(u.Harness).Explain(u.Name)
		out = append(out, ToolRow{Harness: u.Harness, Name: u.Name, Calls: u.Calls, InputBytes: u.Input,
			OutputBytes: u.Output, Input: rule.Input.String(), Output: rule.Output.String(), IndexInput: rule.IndexInput,
			IndexOutput: rule.IndexOutput, Source: e.Origin, Pattern: e.Pattern, Unmatched: e.Origin == policy.OriginDefault})
	}
	return out
}
