package indexer_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/indexer"
)

func TestIndexProject_SurfacesCorruptedIndexInsteadOfSilentlySkipping(t *testing.T) {
	for _, table := range []string{"indexed_files", "index_chunks", "chunk_search", "meta"} {
		t.Run("table "+table+" dropped", func(t *testing.T) {
			root := t.TempDir()
			db := openWorkspaceDB(t, root)
			write(t, filepath.Join(root, "a.go"), "package a\n")
			mustIndex(t, db, root, config.DefaultIgnoredDirs)

			_, err := db.Exec("DROP TABLE " + table)
			require.NoError(t, err)
			write(t, filepath.Join(root, "b.go"), "package b\n")

			_, err = indexer.IndexProject(db, root, config.DefaultIgnoredDirs)

			require.Error(t, err)
		})
	}
}

func TestIndexProject_ClosedDatabaseReturnsError(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)
	write(t, filepath.Join(root, "a.go"), "package a\n")
	require.NoError(t, db.Close())

	_, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs)

	require.Error(t, err)
}

func TestIndexProject_UnreadableFileIsReportedNotSwallowed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits are not enforced for root")
	}
	root := t.TempDir()
	db := openWorkspaceDB(t, root)
	path := filepath.Join(root, "secret_plan.go")
	write(t, path, "package a\n")
	require.NoError(t, os.Chmod(path, 0o000))
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

	_, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "secret_plan.go")
}

func TestIndexProject_MissingRootFails(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)

	_, err := indexer.IndexProject(db, filepath.Join(root, "does-not-exist"), config.DefaultIgnoredDirs)

	require.Error(t, err)
}

func TestReindexFile_RejectsPathsOutsideProject(t *testing.T) {
	root := t.TempDir()
	db := openWorkspaceDB(t, root)

	err := indexer.ReindexFile(db, root, filepath.Join(t.TempDir(), "elsewhere.go"), config.DefaultIgnoredDirs)

	require.Error(t, err)
}
