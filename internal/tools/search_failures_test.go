package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/indexer"
)

var searchFixture = map[string]string{
	"main.go": "package main\n\nfunc ProcessData() {\n\treturn\n}\n",
}

func TestPerformSearch_RejectsMalformedFiltersBeforeAnyIndexWork(t *testing.T) {
	root, db := setupEditWorkspace(t, searchFixture)

	tests := []struct {
		name string
		opts SearchOptions
	}{
		{"unknown kind filter", SearchOptions{Kind: "banana"}},
		{"unknown language filter", SearchOptions{Lang: "klingon"}},
		{"glob with unbalanced bracket", SearchOptions{Glob: "[abc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PerformSearch(db, root, "ProcessData", tt.opts)
			require.Error(t, err)
		})
	}
}

func TestPerformSearch_ReadOnlyModeMarksResultsAsStale(t *testing.T) {
	root, db := setupEditWorkspace(t, searchFixture)

	resp, err := PerformSearch(db, root, "ProcessData", SearchOptions{ReadOnly: true})
	require.NoError(t, err)

	assert.True(t, resp.Stale)
	assert.Equal(t, "readonly", resp.StaleReason)
	assert.NotEmpty(t, resp.Results, "read-only search still answers from the existing index")
}

func TestPerformSearch_SurfacesStorageFailuresInsteadOfEmptyResults(t *testing.T) {
	tests := []struct {
		name     string
		sabotage string
		wantErr  string
	}{
		{"meta table lost", "DROP TABLE meta", "index timestamp"},
		{"manifest table lost", "DROP TABLE indexed_files", ""},
		{"fts table lost", "DROP TABLE chunk_search", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, db := setupEditWorkspace(t, searchFixture)
			_, err := db.Exec(tt.sabotage)
			require.NoError(t, err)

			_, err = PerformSearch(db, root, "ProcessData", SearchOptions{NoRefresh: true})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestPerformSearch_ClosedDatabaseReportsError(t *testing.T) {
	root, db := setupEditWorkspace(t, searchFixture)
	require.NoError(t, db.Close())

	_, err := PerformSearch(db, root, "ProcessData", SearchOptions{NoRefresh: true})
	require.Error(t, err)
}

func TestPerformSearch_MultiTermQueryFallsBackToAnyTermMatch(t *testing.T) {
	root, db := setupEditWorkspace(t, searchFixture)

	resp, err := PerformSearch(db, root, "ProcessData nonexistentterm", SearchOptions{NoRefresh: true, Limit: 100})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Results, "OR fallback should still locate the chunk matching one term")
}

func TestPerformSearch_EmptyKeywordReturnsNoResultsWithoutError(t *testing.T) {
	root, db := setupEditWorkspace(t, searchFixture)

	resp, err := PerformSearch(db, root, "   ", SearchOptions{})
	require.NoError(t, err)
	assert.Empty(t, resp.Results)
}

func TestPerformSearch_MultiTermWithLanguageAndGlobFilters(t *testing.T) {
	root, db := setupEditWorkspace(t, map[string]string{
		"svc/alpha.go": "package svc\n\nfunc HandleAuth() { tokenVerify() }\n",
		"svc/beta.go":  "package svc\n\nfunc HandleBilling() { tokenVerify() }\n",
		"svc/notes.md": "# HandleAuth\n\ntokenVerify\n",
	})

	t.Run("AND matches satisfy limit under language filter", func(t *testing.T) {
		resp, err := PerformSearch(db, root, "svc tokenVerify", SearchOptions{
			NoRefresh: true,
			Lang:      "go",
			Limit:     2,
		})
		require.NoError(t, err)
		require.Len(t, resp.Results, 2)
		for _, r := range resp.Results {
			assert.True(t, strings.HasSuffix(r.Filepath, ".go"), "expected .go file, got %s", r.Filepath)
		}
	})

	t.Run("OR fallback respects glob post-filter", func(t *testing.T) {
		resp, err := PerformSearch(db, root, "HandleAuth nonexistentterm", SearchOptions{
			NoRefresh: true,
			Glob:      "svc/*.go",
			Limit:     5,
		})
		require.NoError(t, err)
		require.Len(t, resp.Results, 1)
		assert.Equal(t, "svc/alpha.go", resp.Results[0].Filepath)
	})
}

func TestPerformSearch_ReadOnlyHandleFallsBackToStaleOnDiskChange(t *testing.T) {
	root, db := setupEditWorkspace(t, searchFixture)
	require.NoError(t, db.Close())

	// Add a new file on disk so pre-search refresh attempts a write against the
	// read-only database handle.
	require.NoError(t, os.WriteFile(filepath.Join(root, "extra.go"), []byte("package main\n"), 0o644))

	roDB, err := database.OpenReadOnly(filepath.Join(root, config.DBFile), indexer.Chunking())
	require.NoError(t, err)
	defer roDB.Close()

	resp, err := PerformSearch(roDB, root, "ProcessData", SearchOptions{})
	require.NoError(t, err)
	assert.True(t, resp.Stale)
	assert.Equal(t, "readonly", resp.StaleReason)
	assert.NotEmpty(t, resp.Results)
}
