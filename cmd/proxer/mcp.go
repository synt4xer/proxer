package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/indexer"
	"github.com/synt4xer/proxer/internal/mcpserver"
)

func newMCPCommand(state *cliState) *cobra.Command {
	var toolsProfile string
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve index, search, files, outline, read, batch_read, map, status (and optional edit) over the MCP stdio transport",
		Args:  cobra.NoArgs,
		Annotations: map[string]string{
			manageDBAnnotation: "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			profile, err := config.ResolveToolProfile(toolsProfile)
			if err != nil {
				return err
			}

			dbPath := state.dbPath
			if dbPath == "" {
				dbPath = filepath.Join(state.root, config.DBFile)
			}
			var readOnly bool
			serverDB, err := database.Open(dbPath, database.OpenOptions{
				Chunking:       indexer.Chunking(),
				IndexSensitive: state.cfg.IndexSensitive,
			})
			if err != nil {
				if database.IsReadOnlyError(err) && database.IsReadableFile(dbPath) {
					roDB, roErr := database.OpenReadOnly(dbPath, indexer.Chunking())
					if roErr == nil {
						serverDB = roDB
						readOnly = true
					}
				}
				if serverDB == nil {
					return fmt.Errorf("failed to initialize DB: %w", err)
				}
			}
			defer serverDB.Close()

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			return mcpserver.NewWithOptions(serverDB, state.root, mcpserver.Options{
				IgnoredDirs:      state.cfg.IgnoredDirs,
				IndexSensitive:   state.cfg.IndexSensitive,
				CustomExtensions: state.cfg.Extensions,
				CustomExactNames: state.cfg.ExactNames,
				DBPath:           dbPath,
				ReadOnly:         readOnly,
				InstallMode:      state.installMode,
				SkillDir:         state.skillDir,
				ToolProfile:      profile,
			}).Run(ctx, &mcp.StdioTransport{})
		},
	}
	cmd.Flags().StringVar(&toolsProfile, "tools", "", "MCP tool profile: retrieval (default) or full (includes edit) (also $"+config.ToolsEnvVar+")")
	return cmd
}
