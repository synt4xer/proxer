package database_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
)

var defaultChunking = database.Chunking{Size: 60, Overlap: 15}

func TestOpen_RejectsUnusableLocations(t *testing.T) {
	t.Run("index directory path is occupied by a regular file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "blocker")
		require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))

		_, err := database.Open(filepath.Join(blocker, "index.db"), database.OpenOptions{Chunking: defaultChunking})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "index directory")
	})

	t.Run("existing file is not an SQLite database", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "garbage.db")
		require.NoError(t, os.WriteFile(path, []byte("this is definitely not sqlite, just text padding to be long enough for a header check"), 0o644))

		_, err := database.Open(path, database.OpenOptions{Chunking: defaultChunking})

		require.Error(t, err)
	})

	t.Run("database file without write permission points the user at PROXER_DB", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission bits are not enforced for root")
		}
		path := filepath.Join(t.TempDir(), "locked.db")
		db, err := database.Open(path, database.OpenOptions{Chunking: defaultChunking})
		require.NoError(t, err)
		require.NoError(t, db.Close())
		require.NoError(t, os.Chmod(path, 0o000))
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

		_, err = database.Open(path, database.OpenOptions{Chunking: defaultChunking})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "PROXER_DB")
	})
}

func TestOpen_ChangedChunkWindowEmptiesTheOldIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")

	db, err := database.Open(path, database.OpenOptions{Chunking: defaultChunking})
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO indexed_files (filepath, size, mtime_ns, hash) VALUES ('a.go', 1, 1, 'h')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	db, err = database.Open(path, database.OpenOptions{Chunking: database.Chunking{Size: 30, Overlap: 5}})
	require.NoError(t, err)
	defer db.Close()

	var n int
	require.NoError(t, db.Get(&n, `SELECT count(*) FROM indexed_files`))
	assert.Zero(t, n, "rows built with another chunk window must not survive")
}

func TestOpenReadOnly_SchemaMismatchIsRefusedInsteadOfMisread(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	db, err := database.Open(path, database.OpenOptions{Chunking: defaultChunking})
	require.NoError(t, err)
	require.NoError(t, db.Close())

	_, err = database.OpenReadOnly(path, database.Chunking{Size: 99, Overlap: 9})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not match")
}

func TestOpenReadOnly_MissingDatabaseFails(t *testing.T) {
	_, err := database.OpenReadOnly(filepath.Join(t.TempDir(), "absent.db"), defaultChunking)
	require.Error(t, err)
}

func TestReadStatusMeta_ReportsCorruptedIndexInsteadOfZeroes(t *testing.T) {
	for _, table := range []string{"index_chunks", "indexed_files", "meta"} {
		t.Run("missing "+table, func(t *testing.T) {
			db, err := database.Open(filepath.Join(t.TempDir(), "index.db"), database.OpenOptions{Chunking: defaultChunking})
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec("DROP TABLE " + table)
			require.NoError(t, err)

			_, err = database.ReadStatusMeta(db)

			require.Error(t, err)
		})
	}
}

func TestMetaAccessors_FailOnClosedDatabase(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "index.db"), database.OpenOptions{Chunking: defaultChunking})
	require.NoError(t, err)
	require.NoError(t, db.Close())

	_, err = database.IndexedAt(db)
	assert.Error(t, err)
	_, err = database.PurgePending(db)
	assert.Error(t, err)
	_, err = database.WritesSinceOptimize(db)
	assert.Error(t, err)
	_, err = database.Files(db)
	assert.Error(t, err)
	assert.Error(t, database.CheckWritable(t.Context(), db))
}
