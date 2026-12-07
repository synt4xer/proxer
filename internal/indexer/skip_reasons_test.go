package indexer_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
)

func TestIndexProject_ReportsEverySkipReasonOfAMessyRepository(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)

	write(t, filepath.Join(root, ".gitignore"), "generated.go\n")
	write(t, filepath.Join(root, "main.go"), "package main\n")
	write(t, filepath.Join(root, "generated.go"), "package main\n")
	write(t, filepath.Join(root, "logo.png"), "not really a png")
	write(t, filepath.Join(root, ".env"), "SECRET=1\n")
	write(t, filepath.Join(root, "bundle.min.js"), strings.Repeat("x", config.MaxLineWidth+10)+"\n")
	write(t, filepath.Join(root, "huge.txt"), strings.Repeat("a\n", config.MaxFileSize/2+10))

	refreshed := mustIndex(t, db, root, config.DefaultIgnoredDirs)

	assert.Equal(t, 1, refreshed.Added, "only main.go is indexable")
	assert.Equal(t, 6, refreshed.Skipped)
	require.NotNil(t, refreshed.SkippedByReason)
	assert.Equal(t, domain.SkippedCounts{
		IgnoredFiles: 1,
		Extension:    2, // logo.png and the .gitignore file itself
		Sensitive:    1,
		Minified:     1,
		Size:         1,
	}, *refreshed.SkippedByReason)
}

func TestIndexProject_FilesIgnoredByGitignoreDoNotLeakIntoIndex(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)

	write(t, filepath.Join(root, ".gitignore"), "secret_notes.md\n")
	write(t, filepath.Join(root, "secret_notes.md"), "# private\n")
	write(t, filepath.Join(root, "README.md"), "# public\n")

	mustIndex(t, db, root, config.DefaultIgnoredDirs)

	assert.Equal(t, []string{"README.md"}, indexedFilepaths(t, db))
}

func TestIndexProject_SymlinkPointingOutsideRootIsNotFollowed(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	db := openWorkspaceDB(t, root)

	write(t, filepath.Join(outside, "leak.go"), "package leak\n")
	write(t, filepath.Join(root, "main.go"), "package main\n")
	require.NoError(t, os.Symlink(filepath.Join(outside, "leak.go"), filepath.Join(root, "link.go")))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "linkdir")))

	mustIndex(t, db, root, config.DefaultIgnoredDirs)

	assert.Equal(t, []string{"main.go"}, indexedFilepaths(t, db))
}

func TestIndexProject_FileTurnedUnindexableIsDroppedOnRefresh(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)
	path := filepath.Join(root, "data.txt")

	write(t, path, "small\n")
	mustIndex(t, db, root, config.DefaultIgnoredDirs)
	require.NotEmpty(t, chunkRowIDs(t, db, "data.txt"))

	write(t, path, strings.Repeat("a\n", config.MaxFileSize/2+10))
	touch(t, path)
	refreshed := mustIndex(t, db, root, config.DefaultIgnoredDirs)

	assert.Equal(t, 1, refreshed.Skipped)
	require.NotNil(t, refreshed.SkippedByReason)
	assert.Equal(t, 1, refreshed.SkippedByReason.Size)
	assert.Empty(t, chunkRowIDs(t, db, "data.txt"))
}

func TestIndexProject_RefreshBaseCarriesSkipCounts(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)
	write(t, filepath.Join(root, "a.go"), "package a\n")
	write(t, filepath.Join(root, "b.png"), "x")
	mustIndex(t, db, root, config.DefaultIgnoredDirs)

	write(t, filepath.Join(root, "c.go"), "package c\n")
	refreshed := mustIndex(t, db, root, config.DefaultIgnoredDirs)

	assert.Equal(t, 1, refreshed.Added)
	assert.Equal(t, 1, refreshed.Skipped, "unchanged skipped file stays counted in later refreshes")
	require.NotNil(t, refreshed.SkippedByReason)
	assert.Equal(t, 1, refreshed.SkippedByReason.Extension)
}

func TestIndexProject_SkipCountsAreMergedAcrossTopLevelDirectories(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)
	for _, dir := range []string{"api", "web", "docs", "scripts", "tools", "infra"} {
		write(t, filepath.Join(root, dir, "keep.go"), "package x\n")
		write(t, filepath.Join(root, dir, "photo.png"), "binary")
		write(t, filepath.Join(root, dir, ".env"), "TOKEN=1\n")
	}

	refreshed := mustIndex(t, db, root, config.DefaultIgnoredDirs)

	assert.Equal(t, 6, refreshed.Added)
	assert.Equal(t, 12, refreshed.Skipped)
	require.NotNil(t, refreshed.SkippedByReason)
	assert.Equal(t, domain.SkippedCounts{Extension: 6, Sensitive: 6}, *refreshed.SkippedByReason)
}
