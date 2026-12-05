package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
}

func TestPerformBatchReadMixedPolyglot(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "handler.go", `package main

func Handle() string {
	return Service()
}

func Helper() string {
	return "ok"
}
`)
	writeTestFile(t, root, "service.ts", `export function runService(id: string): string {
  return id.trim();
}
`)
	writeTestFile(t, root, "repo.py", `def fetch_item(item_id):
    return {"id": item_id}
`)

	res, err := PerformBatchRead(root, []domain.BatchReadTarget{
		{Filepath: "handler.go", Symbol: "Handle", Numbered: true},
		{Filepath: "handler.go", Symbol: "Helper"},
		{Filepath: "service.ts", Symbol: "runService"},
		{Filepath: "repo.py", StartLine: 1, EndLine: 2},
	})
	require.NoError(t, err)
	assert.Equal(t, root, res.Root)
	assert.False(t, res.Truncated)
	assert.Empty(t, res.OmittedTargets)
	require.Len(t, res.Results, 4)

	assert.Equal(t, "handler.go", res.Results[0].Filepath)
	assert.Equal(t, 3, res.Results[0].StartLine)
	assert.Equal(t, 5, res.Results[0].EndLine)
	assert.Contains(t, res.Results[0].Content, "3\tfunc Handle() string {")
	assert.NotEmpty(t, res.Results[0].Hash)

	assert.Equal(t, "handler.go", res.Results[1].Filepath)
	assert.Equal(t, res.Results[0].Hash, res.Results[1].Hash)
	assert.Contains(t, res.Results[1].Content, "func Helper()")

	assert.Equal(t, "service.ts", res.Results[2].Filepath)
	assert.Contains(t, res.Results[2].Content, "runService")

	assert.Equal(t, "repo.py", res.Results[3].Filepath)
	assert.Equal(t, 1, res.Results[3].StartLine)
	assert.Equal(t, 2, res.Results[3].EndLine)
	assert.Contains(t, res.Results[3].Content, "fetch_item")

	// Zero SQLite DB created.
	_, statErr := os.Stat(filepath.Join(root, config.DBFile))
	assert.True(t, os.IsNotExist(statErr))
}

func TestPerformBatchReadSharedBudgetAndOmittedTargets(t *testing.T) {
	root := t.TempDir()

	// Create three files where file1 + file2 exceed 64 KB.
	line := strings.Repeat("a", 199) + "\n" // 200 bytes/line
	var big strings.Builder
	for range 250 {
		big.WriteString(line) // 50,000 bytes
	}
	writeTestFile(t, root, "a.txt", big.String())
	writeTestFile(t, root, "b.txt", big.String())
	writeTestFile(t, root, "c.txt", "hello\n")

	res, err := PerformBatchRead(root, []domain.BatchReadTarget{
		{Filepath: "a.txt", StartLine: 1, EndLine: 250},
		{Filepath: "b.txt", StartLine: 1, EndLine: 250},
		{Filepath: "c.txt", StartLine: 1, EndLine: 10},
	})
	require.NoError(t, err)
	assert.True(t, res.Truncated)
	assert.LessOrEqual(t, res.TotalBytes, config.MaxReadBytes)
	require.Len(t, res.Results, 2)
	assert.False(t, res.Results[0].Truncated)
	assert.True(t, res.Results[1].Truncated)
	assert.Greater(t, res.Results[1].NextStart, 1)
	require.Len(t, res.OmittedTargets, 1)
	assert.Equal(t, "c.txt", res.OmittedTargets[0].Filepath)

	// When the first target consumes almost the entire 64 KB budget so even 1 line
	// of the second target doesn't fit, target 1 is omitted rather than returned empty.
	var exact strings.Builder
	for range 327 {
		exact.WriteString(line) // 327 * 200 = 65,400 bytes (leaves 136 bytes < 200)
	}
	writeTestFile(t, root, "full.txt", exact.String())
	res2, err := PerformBatchRead(root, []domain.BatchReadTarget{
		{Filepath: "full.txt", StartLine: 1, EndLine: 327},
		{Filepath: "b.txt", StartLine: 1, EndLine: 10},
		{Filepath: "c.txt", StartLine: 1, EndLine: 10},
	})
	require.NoError(t, err)
	assert.True(t, res2.Truncated)
	assert.LessOrEqual(t, res2.TotalBytes, config.MaxReadBytes)
	require.Len(t, res2.Results, 1)
	require.Len(t, res2.OmittedTargets, 2)
	assert.Equal(t, "b.txt", res2.OmittedTargets[0].Filepath)
	assert.Equal(t, "c.txt", res2.OmittedTargets[1].Filepath)
}

func TestPerformBatchReadValidationAndErrors(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "a.go", "package main\nfunc Foo() {}\nfunc Foo() {}\n")

	_, err := PerformBatchRead(root, nil)
	assert.ErrorContains(t, err, "cannot be empty")

	_, err = PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: ""}})
	assert.ErrorContains(t, err, "filepath cannot be empty")

	_, err = PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: "a.go", Symbol: "Foo", StartLine: 1}})
	assert.ErrorContains(t, err, "cannot be combined")

	_, err = PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: "../escape.go"}})
	assert.Error(t, err)

	_, err = PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: "missing.go"}})
	assert.ErrorContains(t, err, "not found")

	_, err = PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: "a.go", Symbol: "NoSuch"}})
	assert.ErrorContains(t, err, "not found")

	_, err = PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: "a.go", Symbol: "Foo"}})
	assert.ErrorContains(t, err, "ambiguous")
}

func TestPerformMapPolyglotRankingAndBudget(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "main.go", `package main

func StartServer(port int) error {
	return nil
}

func helper() {}
`)
	writeTestFile(t, root, "pkg/service.go", `package pkg

type Service struct{}

func (s *Service) Run() {}
func NewService() *Service { return &Service{} }
`)
	writeTestFile(t, root, "pkg/service_test.go", `package pkg

import "testing"

func TestService(t *testing.T) {}
`)
	writeTestFile(t, root, "web/app.ts", `export class Client {
  connect(): void {}
}
export function createClient(): Client {
  return new Client();
}
`)
	writeTestFile(t, root, "README.md", "# Project\n\n## Overview\n")
	writeTestFile(t, root, "node_modules/ignored.js", "export function nope() {}\n")

	res, err := PerformMap(root, MapOptions{IgnoredDirs: config.DefaultIgnoredDirs})
	require.NoError(t, err)
	assert.Equal(t, root, res.Root)
	assert.Equal(t, 5, res.FilesTotal)
	assert.Equal(t, 5, res.FilesShown)
	assert.False(t, res.Truncated)
	assert.Equal(t, 1, res.IgnoredDirs)

	// Verify ranking: KindCode shallow entrypoint (main.go) before deeper/test/docs.
	require.GreaterOrEqual(t, len(res.Files), 5)
	assert.Equal(t, "main.go", res.Files[0].Filepath)
	assert.Equal(t, "code", res.Files[0].Kind)
	assert.Equal(t, "go", res.Files[0].Language)
	assert.NotEmpty(t, res.Files[0].Hash)
	// Go prefers exported top-level symbols when present.
	require.Len(t, res.Files[0].Symbols, 1)
	assert.Equal(t, "StartServer", res.Files[0].Symbols[0].Name)
	assert.Greater(t, res.Files[0].Symbols[0].NameLine, 0)
	assert.Greater(t, res.Files[0].Symbols[0].NameColumn, 0)

	// Test and Docs follow Code.
	assert.Equal(t, "test", res.Files[3].Kind)
	assert.Equal(t, "docs", res.Files[4].Kind)

	// Verify strict --max-bytes enforcement.
	smallRes, err := PerformMap(root, MapOptions{IgnoredDirs: config.DefaultIgnoredDirs, MaxBytes: 550})
	require.NoError(t, err)
	assert.True(t, smallRes.Truncated)
	assert.Equal(t, 5, smallRes.FilesTotal)
	assert.Less(t, smallRes.FilesShown, smallRes.FilesTotal)
	encoded, encErr := EncodeJSON(smallRes)
	require.NoError(t, encErr)
	assert.LessOrEqual(t, len(encoded), 550)

	// Verify clamping and filters.
	assert.Equal(t, config.DefaultMapMaxBytes, clampMapMaxBytes(0))
	assert.Equal(t, config.MaxMapMaxBytes, clampMapMaxBytes(999999))

	goOnly, err := PerformMap(root, MapOptions{Lang: "go", PathPrefix: "pkg", MaxDepth: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, goOnly.FilesTotal)
	for _, f := range goOnly.Files {
		assert.Equal(t, "go", f.Language)
		assert.True(t, strings.HasPrefix(f.Filepath, "pkg/"))
	}

	// Verify error cases.
	_, err = PerformMap(root, MapOptions{MaxDepth: -1})
	assert.ErrorContains(t, err, "max-depth")
	_, err = PerformMap(root, MapOptions{PathPrefix: "../bad"})
	assert.Error(t, err)

	// Zero SQLite DB created.
	_, statErr := os.Stat(filepath.Join(root, config.DBFile))
	assert.True(t, os.IsNotExist(statErr))

	// Verify hash matches indexer.ContentHash.
	rawMain, err := os.ReadFile(filepath.Join(root, "main.go"))
	require.NoError(t, err)
	assert.Equal(t, indexer.ContentHash(rawMain), res.Files[0].Hash)
	_ = fmt.Sprintf("verified %s", res.Files[0].Hash)
}
