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

	// When the first target consumes the entire 64 KB budget down to zero,
	// the loop stops immediately on the next target via remaining <= 0.
	exactLine := strings.Repeat("a", 255) + "\n" // 256 bytes/line
	var exactBudget strings.Builder
	for range 256 {
		exactBudget.WriteString(exactLine) // 256 * 256 = 65,536 bytes == MaxReadBytes
	}
	writeTestFile(t, root, "exact.txt", exactBudget.String())
	res3, err := PerformBatchRead(root, []domain.BatchReadTarget{
		{Filepath: "exact.txt", StartLine: 1, EndLine: 256},
		{Filepath: "c.txt", StartLine: 1, EndLine: 10},
	})
	require.NoError(t, err)
	assert.True(t, res3.Truncated)
	assert.Equal(t, config.MaxReadBytes, res3.TotalBytes)
	require.Len(t, res3.Results, 1)
	require.Len(t, res3.OmittedTargets, 1)
	assert.Equal(t, "c.txt", res3.OmittedTargets[0].Filepath)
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

	require.NoError(t, os.Mkdir(filepath.Join(root, "adir"), 0o755))
	_, err = PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: "adir"}})
	assert.ErrorContains(t, err, "failed to open file")

	defaultRange, err := PerformBatchRead(root, []domain.BatchReadTarget{{Filepath: "a.go"}})
	require.NoError(t, err)
	require.Len(t, defaultRange.Results, 1)
	assert.Equal(t, 1, defaultRange.Results[0].StartLine)
	assert.Equal(t, 3, defaultRange.Results[0].EndLine)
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

func TestPerformMapEdgeCasesAndSymbolFitting(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package-lock.json", "{}\n")
	writeTestFile(t, root, "pkg/empty.go", "package pkg\n")
	writeTestFile(t, root, "pkg/alpha.go", "package pkg\nfunc Alpha() {}\n")
	writeTestFile(t, root, "pkg/beta.go", "package pkg\nfunc Beta() {}\n")
	writeTestFile(t, root, "pkg/two.go", "package pkg\nfunc One() {}\nfunc Two() {}\n")
	writeTestFile(t, root, "pkg/methods.go", "package pkg\nfunc (s *Service) OnlyMethod() {}\n")

	// Symlink escaping root is skipped during outline extraction (c.entry == nil).
	outside := filepath.Join(t.TempDir(), "outside.go")
	require.NoError(t, os.WriteFile(outside, []byte("package outside\nfunc Secret() {}\n"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "escape.go")))

	// Unreadable file is skipped during outline extraction (when not running as root).
	if os.Geteuid() != 0 {
		unreadable := filepath.Join(root, "unreadable.go")
		require.NoError(t, os.WriteFile(unreadable, []byte("package main\nfunc Hidden() {}\n"), 0o000))
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })
	}

	res, err := PerformMap(root, MapOptions{IgnoredDirs: config.DefaultIgnoredDirs})
	require.NoError(t, err)

	byPath := make(map[string]domain.MapFileEntry, len(res.Files))
	for _, f := range res.Files {
		byPath[f.Filepath] = f
	}

	assert.Equal(t, "assets", byPath["package-lock.json"].Kind)
	assert.Empty(t, byPath["package-lock.json"].Symbols)
	assert.Empty(t, byPath["pkg/empty.go"].Symbols)
	require.Len(t, byPath["pkg/methods.go"].Symbols, 1)
	assert.Equal(t, "OnlyMethod", byPath["pkg/methods.go"].Symbols[0].Name)
	_, hasEscape := byPath["escape.go"]
	assert.False(t, hasEscape)

	// Ranking within pkg/ (same kind, same depth): two(2) -> alpha(1) -> beta(1) -> methods(1) -> empty(0).
	var pkgOrder []string
	for _, f := range res.Files {
		if strings.HasPrefix(f.Filepath, "pkg/") {
			pkgOrder = append(pkgOrder, f.Filepath)
		}
	}
	assert.Equal(t, []string{
		"pkg/two.go",
		"pkg/alpha.go",
		"pkg/beta.go",
		"pkg/methods.go",
		"pkg/empty.go",
	}, pkgOrder)

	// Verify fitEntrySymbols trims symbols on the last included file to fit MaxBytes.
	fitRoot := t.TempDir()
	writeTestFile(t, fitRoot, "main.go", "package main\nfunc Entry() {}\n")
	var many strings.Builder
	many.WriteString("package main\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&many, "func ExportedSymbolNumber%02d() {}\n", i)
	}
	writeTestFile(t, fitRoot, "z_many.go", many.String())

	singleRes, err := PerformMap(fitRoot, MapOptions{MaxBytes: 100000})
	require.NoError(t, err)
	require.Len(t, singleRes.Files, 2)
	mainOnly := singleRes
	mainOnly.Files = singleRes.Files[:1]
	mainOnly.FilesShown = 1
	mainOnly.Truncated = true
	baseEncoded, err := EncodeJSON(mainOnly)
	require.NoError(t, err)

	budget := len(baseEncoded) + 500
	fittedRes, err := PerformMap(fitRoot, MapOptions{MaxBytes: budget})
	require.NoError(t, err)
	assert.True(t, fittedRes.Truncated)
	require.Len(t, fittedRes.Files, 2)
	assert.Equal(t, "z_many.go", fittedRes.Files[1].Filepath)
	assert.Greater(t, len(fittedRes.Files[1].Symbols), 0)
	assert.Less(t, len(fittedRes.Files[1].Symbols), 20)

	fittedEncoded, err := EncodeJSON(fittedRes)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(fittedEncoded), budget)
}
