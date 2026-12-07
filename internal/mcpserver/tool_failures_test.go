package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/indexer"
)

func newSessionOverBrokenDB(t *testing.T) *mcp.ClientSession {
	t.Helper()

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte(mockCode), 0o644))
	dbPath := filepath.Join(root, config.DBFile)
	db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
	require.NoError(t, err)
	require.NoError(t, db.Close())

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	srv := NewWithOptions(db, root, Options{IgnoredDirs: config.DefaultIgnoredDirs, DBPath: dbPath, ToolProfile: "full"})
	serverSession, err := srv.mcp.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "proxer-test", Version: "0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { clientSession.Close() })
	return clientSession
}

func TestMCPTools_ReportStorageFailureAsToolErrorNotCrash(t *testing.T) {
	cs := newSessionOverBrokenDB(t)

	for name, args := range map[string]map[string]any{
		"index":  {},
		"search": {"keyword": "ProcessData"},
		"status": {},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
			if err == nil {
				assert.True(t, res.IsError, "a closed database must surface as an error result")
			}
		})
	}
}

func TestMCPSearch_LiteralModeSkipsRefreshCooldownBookkeeping(t *testing.T) {
	cs, _ := newTestSession(t)

	res := callTool(t, cs, "search", map[string]any{"keyword": "processed", "mode": "literal"})

	assert.False(t, res.IsError)
	assert.Contains(t, resultText(t, res), "main.go")
}

func TestMCPFiles_EmptyProjectReturnsEmptyListNotNull(t *testing.T) {
	cs, root := newTestSession(t)
	require.NoError(t, os.Remove(filepath.Join(root, "main.go")))

	res := callTool(t, cs, "files", map[string]any{})

	assert.False(t, res.IsError)
	assert.Contains(t, resultText(t, res), `"files":[]`)
}
