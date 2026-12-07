package database_test

import (
	"path/filepath"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
)

func openIndexDB(t *testing.T) (string, *sqlx.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "index.db")
	db, err := database.Open(path, database.OpenOptions{Chunking: defaultChunking})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return path, db
}

func TestOpen_ReopeningWithSensitiveIndexingOffPurgesLeakedCredentialRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	db, err := database.Open(path, database.OpenOptions{Chunking: defaultChunking, IndexSensitive: true})
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO indexed_files (filepath, size, mtime_ns, hash) VALUES ('.env', 1, 1, 'h'), ('main.go', 1, 1, 'h')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	db, err = database.Open(path, database.OpenOptions{Chunking: defaultChunking})
	require.NoError(t, err)
	defer db.Close()

	var paths []string
	require.NoError(t, db.Select(&paths, `SELECT filepath FROM indexed_files`))
	assert.Equal(t, []string{"main.go"}, paths)

	pending, err := database.PurgePending(db)
	require.NoError(t, err)
	assert.True(t, pending, "a physical scrub must be scheduled after dropping sensitive rows")
}

func TestScrubAndMaintain_FailOnClosedDatabase(t *testing.T) {
	path, db := openIndexDB(t)
	require.NoError(t, db.Close())

	_, err := database.ScrubPurgedData(db, path)
	assert.Error(t, err)
	_, err = database.Maintain(db, path, database.MaintainOptions{ForceVacuum: true})
	assert.Error(t, err)
}

func TestMaintain_ReportsWarningWhenFTSOptimizeCannotRun(t *testing.T) {
	path, db := openIndexDB(t)
	_, err := db.Exec(`DROP TABLE chunk_search`)
	require.NoError(t, err)

	res, err := database.Maintain(db, path, database.MaintainOptions{ForceVacuum: true})

	require.NoError(t, err, "a failed optimize is advisory, not fatal")
	assert.Contains(t, res.Warning, "optimize failed")
	assert.False(t, res.Optimized)
}

func TestMaintain_CleanRunWithNothingToDoIsANoOp(t *testing.T) {
	path, db := openIndexDB(t)

	res, err := database.Maintain(db, path, database.MaintainOptions{})

	require.NoError(t, err)
	assert.False(t, res.Optimized)
	assert.Empty(t, res.Warning)
}
