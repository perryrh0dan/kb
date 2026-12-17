package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	mcpserver "github.com/user/kb/internal/mcp"
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start MCP server (stdio) — logs written to ~/.kb/kb.log",
	RunE:  runServe,
}

func runServe(cmd *cobra.Command, args []string) error {
	cleanup, err := initLogger(true)
	if err != nil {
		return err
	}
	defer cleanup()

	st, err := openStore()
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	srv := mcpserver.New(st, retrieval(st))
	return srv.Run(cmd.Context())
}
