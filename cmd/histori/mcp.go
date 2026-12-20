package main

import (
	"io"
	"os"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/mcp"
)

func mcpCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve threads_search, threads_list, threads_read and threads_resume over MCP (stdio)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			idx, err := a.index(cmd.Context())
			if err != nil {
				return err
			}
			hostID, _ := a.knownHostID()
			svc := &mcp.Service{Index: idx, HostID: hostID, ResumeTarget: a.cfg.Resume.Target, ResumeMaxTokens: a.cfg.Resume.MaxTokens}
			srv := mcp.NewServer(svc, version)
			if a.stdin == os.Stdin {
				return srv.Run(cmd.Context(), &sdk.StdioTransport{})
			}
			return srv.Run(cmd.Context(), &sdk.IOTransport{Reader: io.NopCloser(a.stdin), Writer: nopWriteCloser{a.out}})
		},
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
