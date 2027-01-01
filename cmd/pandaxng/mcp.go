package main

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"pandaxng/internal/mcpserver"
)

type mcpConfig struct {
	server     mcpserver.Config
	timeoutSet bool
}

func mcpCmd() *cobra.Command {
	var config mcpserver.Config
	cmd := &cobra.Command{
		Use: "mcp", Short: "Serve MCP tools over stdio or Streamable HTTP",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg := mcpConfig{
				server:     config,
				timeoutSet: cmd.Flags().Changed("timeout"),
			}
			return runMCP(cmd.Context(), cfg, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&config.Transport, "transport", "stdio", "MCP transport: stdio or http")
	cmd.Flags().StringVar(&config.Listen, "listen", "127.0.0.1:8080", "HTTP listen address (/mcp endpoint)")
	cmd.Flags().StringVar(&config.Binary, "lightpanda", "lightpanda", "Lightpanda executable")
	cmd.Flags().DurationVar(&config.Timeout, "timeout", 0, "override both tool timeouts (1s–2m; defaults: search 20s, fetch 10s)")
	waitUntilFlag(cmd, &config.WaitUntil, "")
	cmd.Flags().Lookup("wait-until").Usage += "; defaults: search domcontentloaded, fetch networkalmostidle"
	cmd.Flags().StringVar(&config.Language, "language", "en-US", "default browser locale")
	cmd.Flags().BoolVar(&config.DisablePrivateURLs, "disable-private-urls", false, "block browser requests to private networks")
	cmd.Flags().BoolVar(&config.DisableAdblock, "disable-adblock", false, "disable adblock by default for MCP tools")
	return cmd
}

func runMCP(ctx context.Context, cfg mcpConfig, stdin io.Reader, stdout, stderr io.Writer) error {
	if cfg.timeoutSet && cfg.server.Timeout == 0 {
		return fmt.Errorf("mcp: timeout must be between 1s and 2m")
	}
	if err := mcpserver.Serve(ctx, cfg.server, stdin, stdout, stderr); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	return nil
}
