package main

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/index"
)

func statsCmd(a *app) *cobra.Command {
	var asJSON bool
	var top int
	var ff filterFlags
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Show where the bytes of the local index go (tables, roles, fields, tools)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			idx, err := a.index(cmd.Context())
			if err != nil {
				return err
			}
			var f *index.Filter
			if ff.harness != "" || ff.platform != "" || ff.host != "" || len(ff.tags)+len(ff.anyTags)+len(ff.notTags) > 0 {
				ff.all = true // stats count cron sessions unless --platform says otherwise
				v, err := ff.filter(time.Now())
				if err != nil {
					return err
				}
				f = &v
			}
			st, err := idx.Stats(cmd.Context(), f, top)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(a.out, st)
			}
			renderStats(a.out, st)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	cmd.Flags().IntVar(&top, "top", 15, "number of tools to list (0 = all)")
	cmd.Flags().StringVar(&ff.harness, "harness", "", "only sessions of this harness")
	cmd.Flags().StringVar(&ff.platform, "platform", "", "only sessions of this platform")
	cmd.Flags().StringVar(&ff.host, "host", "", "only sessions of this host (name or ID)")
	ff.registerTags(cmd)
	return cmd
}

// humanBytes formats a byte count with binary units.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func pct(n, total int64) string {
	if total <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(n)/float64(total))
}

func renderStats(w io.Writer, st index.StorageStats) {
	scope := ""
	if st.Filtered {
		scope = " matching the filter"
	}
	fmt.Fprintf(w, "index:     %s (%d sessions, %d messages%s)\n", humanBytes(st.FileBytes), st.Sessions, st.Messages, scope)
	fmt.Fprintf(w, "fts:       %s\n", humanBytes(st.FTSBytes))
	fmt.Fprintf(w, "outbox:    %s (%d pending records)\n", humanBytes(st.OutboxBytes), st.OutboxCount)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "\ntables (%s):\n", st.SizeSource)
	for _, t := range st.Tables {
		fmt.Fprintf(tw, "  %s\t%10s\t%6s\n", t.Name, humanBytes(t.Bytes), pct(t.Bytes, st.FileBytes))
	}
	tw.Flush()

	var fieldTotal int64
	for _, f := range st.Fields {
		fieldTotal += f.Bytes
	}
	fmt.Fprintln(w, "\nmessage fields (role / field):")
	for _, f := range st.Fields {
		if f.Bytes == 0 {
			continue
		}
		fmt.Fprintf(tw, "  %s\t%s\t%10s\t%6s\n", f.Role, f.Field, humanBytes(f.Bytes), pct(f.Bytes, fieldTotal))
	}
	tw.Flush()

	fmt.Fprintln(w, "\ntools (calls, input, output, total):")
	for _, t := range st.Tools {
		fmt.Fprintf(tw, "  %s\t%6d\t%10s\t%10s\t%10s\n", t.Name, t.Calls, humanBytes(t.Input), humanBytes(t.Output), humanBytes(t.Total()))
	}
	tw.Flush()
	if st.ToolsOmitted > 0 {
		fmt.Fprintf(w, "  … %d more (--top 0 for all)\n", st.ToolsOmitted)
	}
}
