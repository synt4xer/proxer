package database

import (
	"fmt"

	"github.com/jmoiron/sqlx"
)

// FileRecord is one manifest row: the cheap gate (size and modification time)
// that decides whether a file has to be read again, and the content hash that
// decides whether a file whose stat moved has to be re-chunked.
type FileRecord struct {
	Path    string
	Size    int64
	MTimeNS int64
	Hash    string
}

// Files reads the whole manifest into memory. Every delta build needs it, and
// one row per file is small next to the chunks it describes.
func Files(db *sqlx.DB) (map[string]FileRecord, error) {
	rows, err := db.Query("SELECT filepath, size, mtime_ns, hash FROM indexed_files")
	if err != nil {
		return nil, fmt.Errorf("failed to read the index manifest: %w", err)
	}
	defer rows.Close()

	manifest := make(map[string]FileRecord)
	for rows.Next() {
		var rec FileRecord
		if err := rows.Scan(&rec.Path, &rec.Size, &rec.MTimeNS, &rec.Hash); err != nil {
			return nil, fmt.Errorf("failed to read the index manifest: %w", err)
		}
		manifest[rec.Path] = rec
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read the index manifest: %w", err)
	}
	return manifest, nil
}

// Remove drops a file from both the chunks and the manifest. A path the caller
// stopped seeing must not survive in either store, or the next delta would treat
// the leftover chunks as current.
func Remove(tx *sqlx.Tx, rel string) error {
	if err := DeleteChunks(tx, rel); err != nil {
		return err
	}

	if _, err := tx.Exec("DELETE FROM indexed_files WHERE filepath = ?", rel); err != nil {
		return fmt.Errorf("failed to drop the manifest row for %s: %w", rel, err)
	}

	return nil
}
