package mcpserver

import (
	"context"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
)

const mockCode = `package main

func ProcessData() string {
	return "processed"
}
`

func newTestSession(t *testing.T) (*mcp.ClientSession, string) {
	t.Helper()
	return newTestSessionWithOptions(t, Options{IgnoredDirs: config.DefaultIgnoredDirs})
}

func newTestSessionWithProfile(t *testing.T, profile string) (*mcp.ClientSession, string) {
	t.Helper()
	return newTestSessionWithOptions(t, Options{
		IgnoredDirs: config.DefaultIgnoredDirs,
		ToolProfile: profile,
	})
}

func newTestSessionWithIgnores(t *testing.T, ignoredDirs []string) (*mcp.ClientSession, string) {
	t.Helper()
	return newTestSessionWithOptions(t, Options{IgnoredDirs: ignoredDirs})
}

func newTestSessionWithOptions(t *testing.T, opts Options) (*mcp.ClientSession, string) {
	t.Helper()

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte(mockCode), 0o644))

	db, err := database.Open(filepath.Join(root, config.DBFile), database.OpenOptions{Chunking: indexer.Chunking()})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	serverSession, err := NewWithOptions(db, root, opts).mcp.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "proxer-test", Version: "0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { clientSession.Close() })

	return clientSession, root
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()

	require.NotEmpty(t, res.Content)
	text, ok := res.Content[0].(*mcp.TextContent)
	require.True(t, ok, "expected text content, got %T", res.Content[0])
	return text.Text
}

func TestServerDefaultRetrievalProfileAndPayloadBudget(t *testing.T) {
	cs, _ := newTestSession(t)

	initRes := cs.InitializeResult()
	require.NotNil(t, initRes)
	for _, toolName := range []string{"index", "search", "files", "outline", "read", "batch_read", "map", "status"} {
		assert.Contains(t, initRes.Instructions, toolName)
	}
	assert.Contains(t, initRes.Instructions, "eight retrieval tools")
	assert.NotContains(t, initRes.Instructions, "edit")

	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)

	byName := make(map[string]*mcp.Tool, len(list.Tools))
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		byName[tool.Name] = tool
	}
	assert.ElementsMatch(t, []string{"index", "search", "files", "outline", "read", "batch_read", "map", "status"}, names)
	assert.NotContains(t, byName, "edit", "default retrieval profile must omit edit")
	assert.Contains(t, byName["search"].Description, "hashes")
	assert.Contains(t, byName["read"].Description, "64 KB")
	assert.Contains(t, byName["outline"].Description, "64 KB")
	assert.Contains(t, byName["batch_read"].Description, "64 KB")
	assert.Contains(t, byName["map"].Description, "repository map")
	assert.Contains(t, byName["status"].Description, "metadata")

	encoded, err := json.Marshal(list.Tools)
	require.NoError(t, err)
	assert.Less(t, len(encoded), 13500, "tightened retrieval tools/list payload should stay compact")
}

func TestServerFullProfileExposesEditAndMetadata(t *testing.T) {
	cs, _ := newTestSessionWithProfile(t, config.ToolProfileFull)

	initRes := cs.InitializeResult()
	require.NotNil(t, initRes)
	for _, toolName := range []string{"index", "search", "files", "outline", "read", "batch_read", "map", "edit", "status"} {
		assert.Contains(t, initRes.Instructions, toolName)
	}
	assert.Contains(t, initRes.Instructions, "nine tools")

	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)

	byName := make(map[string]*mcp.Tool, len(list.Tools))
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		byName[tool.Name] = tool
	}
	assert.ElementsMatch(t, []string{"index", "search", "files", "outline", "read", "batch_read", "map", "edit", "status"}, names)
	assert.Contains(t, byName["edit"].Description, "old_content")
	assert.Contains(t, byName["edit"].Description, "SHA-256")

	encoded, err := json.Marshal(list.Tools)
	require.NoError(t, err)
	assert.Less(t, len(encoded), 15000, "tightened full tools/list payload should stay compact")
}

func TestServerWorkflow(t *testing.T) {
	cs, root := newTestSessionWithProfile(t, config.ToolProfileFull)

	indexRes := callTool(t, cs, "index", map[string]any{})
	require.False(t, indexRes.IsError)
	assert.Contains(t, resultText(t, indexRes), "indexed_successfully")

	filesRes := callTool(t, cs, "files", map[string]any{"lang": "go"})
	require.False(t, filesRes.IsError)
	var filesResp domain.FilesResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, filesRes)), &filesResp))
	assert.Equal(t, []string{"main.go"}, filesResp.Files)

	badFilesRes := callTool(t, cs, "files", map[string]any{"max_depth": -1})
	assert.True(t, badFilesRes.IsError)

	literalRes := callTool(t, cs, "search", map[string]any{
		"keyword":     "processdata",
		"mode":        "literal",
		"ignore_case": true,
		"lang":        "go",
	})
	require.False(t, literalRes.IsError)
	var litFound domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, literalRes)), &litFound))
	require.Len(t, litFound.Results, 1)
	assert.Equal(t, "main.go", litFound.Results[0].Filepath)

	searchRes := callTool(t, cs, "search", map[string]any{"keyword": "ProcessData"})
	require.False(t, searchRes.IsError)
	var found domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, searchRes)), &found))
	require.Len(t, found.Results, 1)
	assert.Equal(t, "main.go", found.Results[0].Filepath)
	assert.Equal(t, root, found.Results[0].Root)
	assert.NotEmpty(t, found.IndexedAt, "search must report when the index last moved")
	require.NotNil(t, found.Refreshed)
	assert.Zero(t, found.Refreshed.Added, "index ran first, so the search refresh must find nothing to do")

	readRes := callTool(t, cs, "read", map[string]any{"filepath": "main.go"})
	require.False(t, readRes.IsError)
	var read domain.ReadResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, readRes)), &read))
	assert.Contains(t, read.Content, "ProcessData")
	assert.Equal(t, root, read.Root)
	assert.Len(t, read.Hash, 64, "read must return a hash for edit to check")

	editRes := callTool(t, cs, "edit", map[string]any{
		"filepath": "main.go",
		"start":    3,
		"end":      3,
		"content":  "\treturn \"edited\"",
		"hash":     read.Hash,
	})
	require.False(t, editRes.IsError)
	assert.Contains(t, resultText(t, editRes), "success")

	updated, err := os.ReadFile(filepath.Join(root, "main.go"))
	require.NoError(t, err)
	assert.Contains(t, string(updated), `return "edited"`)

	reindexed := callTool(t, cs, "search", map[string]any{"keyword": "edited"})
	require.False(t, reindexed.IsError)
	assert.Contains(t, resultText(t, reindexed), "main.go")
}

func TestServerRejectsPathsOutsideTheRoot(t *testing.T) {
	cs, _ := newTestSession(t)

	res := callTool(t, cs, "read", map[string]any{"filepath": "../secret.go"})
	assert.True(t, res.IsError)
	assert.Contains(t, resultText(t, res), "outside the project root")
}

func TestServerRejectsAStaleEditHash(t *testing.T) {
	cs, _ := newTestSessionWithProfile(t, config.ToolProfileFull)

	res := callTool(t, cs, "edit", map[string]any{
		"filepath": "main.go",
		"start":    1,
		"end":      1,
		"content":  "package hijacked",
		"hash":     "deadbeef",
	})
	assert.True(t, res.IsError)
	assert.Contains(t, resultText(t, res), "changed since it was read")
}

func TestServerReturnsNoMatchesWithoutError(t *testing.T) {
	cs, _ := newTestSession(t)

	res := callTool(t, cs, "search", map[string]any{"keyword": "no-such-identifier"})
	require.False(t, res.IsError)

	var response domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, res)), &response))
	assert.Empty(t, response.Results)
	require.NotNil(t, response.Refreshed)
	assert.Equal(t, 1, response.Refreshed.Added, "a missing database must be built, never reported as an empty answer")
}

func TestServerIndexHonorsTheProjectSkipList(t *testing.T) {
	ignored := append(append([]string{}, config.DefaultIgnoredDirs...), "generated")
	cs, root := newTestSessionWithIgnores(t, ignored)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "generated"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "generated", "gen.go"), []byte("func GeneratedMarker() {}\n"), 0o644))

	require.False(t, callTool(t, cs, "index", map[string]any{}).IsError)

	res := callTool(t, cs, "search", map[string]any{"keyword": "GeneratedMarker"})
	require.False(t, res.IsError)

	var response domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, res)), &response))
	assert.Empty(t, response.Results, "the index must honor the skip list the server was built with")
	assert.Zero(t, response.Refreshed.Added, "a file inside an ignored directory must not be picked up by the refresh")
}

func TestServerCoalescesRapidSearchRefreshes(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte(mockCode), 0o644))

	db, err := database.Open(filepath.Join(root, config.DBFile), database.OpenOptions{Chunking: indexer.Chunking()})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	srv := NewWithOptions(db, root, Options{
		IgnoredDirs: config.DefaultIgnoredDirs,
		ToolProfile: config.ToolProfileFull,
	})
	srv.now = func() time.Time { return clock }

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := srv.mcp.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "proxer-test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { cs.Close() })

	var first domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "search", map[string]any{"keyword": "ProcessData"}))), &first))
	require.NotNil(t, first.Refreshed)
	assert.Equal(t, 1, first.Refreshed.Added)

	clock = clock.Add(500 * time.Millisecond)
	var second domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "search", map[string]any{"keyword": "ProcessData"}))), &second))
	assert.Nil(t, second.Refreshed, "search within cooldown should skip refresh")

	var read domain.ReadResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "read", map[string]any{"filepath": "main.go"}))), &read))
	editRes := callTool(t, cs, "edit", map[string]any{
		"filepath": "main.go",
		"start":    3,
		"end":      3,
		"content":  "\treturn \"cooldown\"",
		"hash":     read.Hash,
	})
	require.False(t, editRes.IsError)

	var afterEdit domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "search", map[string]any{"keyword": "cooldown"}))), &afterEdit))
	require.NotNil(t, afterEdit.Refreshed, "edit must invalidate refresh cooldown")

	clock = clock.Add(defaultRefreshCooldown + time.Millisecond)
	var afterCooldown domain.SearchResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, callTool(t, cs, "search", map[string]any{"keyword": "cooldown"}))), &afterCooldown))
	require.NotNil(t, afterCooldown.Refreshed, "search after cooldown expires must refresh again")
}

func TestServerReadNumberedAndAnchorEdit(t *testing.T) {
	cs, root := newTestSessionWithProfile(t, config.ToolProfileFull)
	dupCode := "package main\n\nfunc a() int {\n\treturn 1\n}\n\nfunc b() int {\n\treturn 1\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, "dup.go"), []byte(dupCode), 0o644))

	readRes := callTool(t, cs, "read", map[string]any{
		"filepath": "dup.go",
		"start":    1,
		"end":      10,
		"numbered": true,
	})
	require.False(t, readRes.IsError)
	var readOut domain.ReadResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, readRes)), &readOut))
	assert.Contains(t, readOut.Content, "1\tpackage main\n")
	assert.Contains(t, readOut.Content, "4\t\treturn 1\n")

	// Reject combining old_content with start/end.
	badRes := callTool(t, cs, "edit", map[string]any{
		"filepath":    "dup.go",
		"start":       1,
		"end":         2,
		"old_content": "return 1",
		"content":     "return 2",
	})
	assert.True(t, badRes.IsError)
	assert.Contains(t, resultText(t, badRes), "cannot combine")

	// Anchor edit with occurrence=2 returns new hash for chaining.
	editRes := callTool(t, cs, "edit", map[string]any{
		"filepath":    "dup.go",
		"old_content": "\treturn 1",
		"occurrence":  2,
		"content":     "\treturn 2",
		"hash":        readOut.Hash,
	})
	require.False(t, editRes.IsError)
	var editOut domain.EditResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, editRes)), &editOut))
	assert.Equal(t, "success", editOut.Status)
	assert.NotEmpty(t, editOut.Hash)
	assert.NotEqual(t, readOut.Hash, editOut.Hash)

	updated, err := os.ReadFile(filepath.Join(root, "dup.go"))
	require.NoError(t, err)
	assert.Equal(t, "package main\n\nfunc a() int {\n\treturn 1\n}\n\nfunc b() int {\n\treturn 2\n}\n", string(updated))
}

func TestServerRunStopsCleanlyOnContextCancel(t *testing.T) {
	root := t.TempDir()
	db, err := database.Open(filepath.Join(root, config.DBFile), database.OpenOptions{Chunking: indexer.Chunking()})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	srv := New(db, root, config.DefaultIgnoredDirs)
	ctx, cancel := context.WithCancel(context.Background())
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(ctx, serverTransport)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "proxer-test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)

	cancel()
	_ = cs.Close()
	assert.NoError(t, <-errCh)
}

func TestServerOutlineAndReadSymbol(t *testing.T) {
	cs, _ := newTestSessionWithProfile(t, config.ToolProfileRetrieval)

	outRes := callTool(t, cs, "outline", map[string]any{"filepath": "main.go"})
	require.False(t, outRes.IsError)
	var out domain.OutlineResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, outRes)), &out))
	assert.Equal(t, "go", out.Language)
	assert.Equal(t, "go/ast", out.Engine)
	require.NotEmpty(t, out.Symbols)

	badOut := callTool(t, cs, "outline", map[string]any{"filepath": "missing.go"})
	assert.True(t, badOut.IsError)

	symRes := callTool(t, cs, "read", map[string]any{"filepath": "main.go", "symbol": "ProcessData", "numbered": true})
	require.False(t, symRes.IsError)
	var readOut domain.ReadResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, symRes)), &readOut))
	assert.Contains(t, readOut.Content, "func ProcessData()")

	conflictRes := callTool(t, cs, "read", map[string]any{"filepath": "main.go", "symbol": "ProcessData", "start": 1})
	assert.True(t, conflictRes.IsError)

	missingSymRes := callTool(t, cs, "read", map[string]any{"filepath": "main.go", "symbol": "NoSuchSymbol"})
	assert.True(t, missingSymRes.IsError)
}

func TestServerBatchReadAndMap(t *testing.T) {
	cs, _ := newTestSessionWithProfile(t, config.ToolProfileRetrieval)

	batchRes := callTool(t, cs, "batch_read", map[string]any{
		"targets": []map[string]any{
			{"filepath": "main.go", "symbol": "ProcessData", "numbered": true},
			{"filepath": "main.go", "start_line": 1, "end_line": 2},
		},
	})
	require.False(t, batchRes.IsError)
	var batchOut domain.BatchReadResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, batchRes)), &batchOut))
	assert.False(t, batchOut.Truncated)
	require.Len(t, batchOut.Results, 2)
	assert.Contains(t, batchOut.Results[0].Content, "func ProcessData()")

	badBatch := callTool(t, cs, "batch_read", map[string]any{"targets": []map[string]any{}})
	assert.True(t, badBatch.IsError)

	mapRes := callTool(t, cs, "map", map[string]any{"max_bytes": 4096})
	require.False(t, mapRes.IsError)
	var mapOut domain.MapResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, mapRes)), &mapOut))
	assert.GreaterOrEqual(t, mapOut.FilesTotal, 1)
	assert.Equal(t, mapOut.FilesTotal, mapOut.FilesShown)
	assert.False(t, mapOut.Truncated)

	badMap := callTool(t, cs, "map", map[string]any{"max_depth": -1})
	assert.True(t, badMap.IsError)
}

func TestServerMultiEditAndHashRule(t *testing.T) {
	cs, root := newTestSessionWithProfile(t, config.ToolProfileFull)

	// Range mode without hash is rejected.
	noHash := callTool(t, cs, "edit", map[string]any{
		"filepath": "main.go",
		"start":    1,
		"end":      1,
		"content":  "package main // nohash",
	})
	assert.True(t, noHash.IsError)
	assert.Contains(t, resultText(t, noHash), "--hash is required")

	// Multi-edit via MCP edits array succeeds without hash and returns edits_applied + diff.
	multiRes := callTool(t, cs, "edit", map[string]any{
		"filepath": "main.go",
		"edits": []map[string]any{
			{"old": "package main", "new": "package main // mcp"},
			{"old": "func ProcessData() string {", "new": "func ProcessData() string { // mcp"},
		},
	})
	require.False(t, multiRes.IsError)
	var editOut domain.EditResultJSON
	require.NoError(t, json.Unmarshal([]byte(resultText(t, multiRes)), &editOut))
	assert.Equal(t, "success", editOut.Status)
	assert.Len(t, editOut.EditsApplied, 2)
	assert.Contains(t, editOut.Diff, "+package main // mcp")
	assert.NotEmpty(t, editOut.Hash)

	got, err := os.ReadFile(filepath.Join(root, "main.go"))
	require.NoError(t, err)
	assert.Contains(t, string(got), "func ProcessData() string { // mcp")
}
