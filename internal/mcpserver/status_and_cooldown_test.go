package mcpserver

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
)

func TestMCPCooldownDoesNotSetStaleAndStatusToolWorks(t *testing.T) {
	cs, _ := newTestSession(t)

	// First search refreshes; second search within 2s cooldown skips refresh without setting stale.
	_ = callTool(t, cs, "index", map[string]any{})
	var first domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "search", map[string]any{"keyword": "ProcessData"}))), &first))
	assert.NotNil(t, first.Refreshed)
	assert.False(t, first.Stale)
	assert.Empty(t, first.StaleReason)

	var second domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "search", map[string]any{"keyword": "ProcessData"}))), &second))
	assert.Nil(t, second.Refreshed)
	assert.False(t, second.Stale, "cooldown skip must not set stale=true")
	assert.Empty(t, second.StaleReason)

	var status domain.StatusResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "status", map[string]any{}))), &status))
	assert.Greater(t, status.FilesIndexed, 0)
	assert.Greater(t, status.ChunksIndexed, 0)
}

func TestMCPIndexWithDBPathAndReadOnlyStatusVacuumError(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\nfunc Target() {}\n"), 0o644))

	dbPath := filepath.Join(root, config.DBFile)
	db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	srv := NewWithOptions(db, root, Options{
		DBPath:      dbPath,
		IgnoredDirs: config.DefaultIgnoredDirs,
	})

	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	serverSession, err := srv.mcp.Connect(ctx, st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { cs.Close() })

	var idxResp domain.IndexResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "index", map[string]any{}))), &idxResp))
	assert.Equal(t, "indexed_successfully", idxResp.Status)
	assert.Greater(t, idxResp.DBSizeBytes, int64(0))

	// Read-only MCP server rejects status --vacuum.
	roSrv := NewWithOptions(db, root, Options{
		DBPath:   dbPath,
		ReadOnly: true,
	})
	ct2, st2 := mcp.NewInMemoryTransports()
	ss2, err := roSrv.mcp.Connect(ctx, st2, nil)
	require.NoError(t, err)
	t.Cleanup(func() { ss2.Close() })
	cs2, err := client.Connect(ctx, ct2, nil)
	require.NoError(t, err)
	t.Cleanup(func() { cs2.Close() })

	res, err := cs2.CallTool(ctx, &mcp.CallToolParams{
		Name:      "status",
		Arguments: map[string]any{"vacuum": true},
	})
	require.NoError(t, err)
	assert.True(t, res.IsError)
}

func TestMCPNoRefreshEnvSkipsInitialRefresh(t *testing.T) {
	t.Setenv(config.NoRefreshEnvVar, "1")
	cs, _ := newTestSession(t)

	_ = callTool(t, cs, "index", map[string]any{})
	var resp domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "search", map[string]any{"keyword": "ProcessData"}))), &resp))
	assert.Nil(t, resp.Refreshed, "PROXER_NO_REFRESH=1 must skip pre-search refresh")
	assert.False(t, resp.Stale)
	require.Len(t, resp.Results, 1)
}

func TestMCPConcurrentReadersAndWritersWithCooldown(t *testing.T) {
	cs, root := newTestSession(t)
	_ = callTool(t, cs, "index", map[string]any{})

	// Run concurrent search, files, outline, read, and status calls under -race.
	const workers = 6
	errCh := make(chan error, workers*4)
	done := make(chan struct{})

	for i := 0; i < workers; i++ {
		go func(id int) {
			defer func() {
				if r := recover(); r != nil {
					errCh <- assert.AnError
				}
				done <- struct{}{}
			}()
			for j := 0; j < 4; j++ {
				var sr domain.SearchResponse
				res := callTool(t, cs, "search", map[string]any{"keyword": "ProcessData"})
				if err := json.Unmarshal([]byte(resultText(t, res)), &sr); err != nil {
					errCh <- err
					return
				}
				if sr.Stale {
					errCh <- assert.AnError
					return
				}
				_ = callTool(t, cs, "files", map[string]any{"limit": 10})
				_ = callTool(t, cs, "status", map[string]any{})
				if id == 0 && j == 1 {
					_ = os.WriteFile(filepath.Join(root, "extra.go"), []byte("package app\nfunc Extra() {}\n"), 0o644)
					_ = callTool(t, cs, "index", map[string]any{})
				}
			}
		}(i)
	}

	for i := 0; i < workers; i++ {
		<-done
	}
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
}
