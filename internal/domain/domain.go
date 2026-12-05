package domain

import "github.com/synt4xer/proxer/internal/outline"

type SearchResultDB struct {
	Filepath  string  `db:"filepath"`
	StartLine int     `db:"start_line"`
	EndLine   int     `db:"end_line"`
	Content   string  `db:"content"`
	Score     float64 `db:"score"`
}

// SkippedCounts breaks down RefreshSummary.Skipped by mutually exclusive file
// skip reason (all counts are in files, never directories).
type SkippedCounts struct {
	IgnoredFiles int `json:"ignored_files,omitempty,omitzero"`
	Extension    int `json:"extension,omitempty,omitzero"`
	Sensitive    int `json:"sensitive,omitempty,omitzero"`
	Minified     int `json:"minified,omitempty,omitzero"`
	Size         int `json:"size,omitempty,omitzero"`
}

// RefreshSummary reports what the pre-search refresh changed. It is omitted when
// the caller asked for no refresh, because "zero changes" and "not checked" are
// different answers and only one of them is a claim about the index.
// Skipped is strictly in files; IgnoredDirs counts pruned directory roots
// separately and is never added to Skipped.
type RefreshSummary struct {
	Added           int            `json:"added"`
	Changed         int            `json:"changed"`
	Removed         int            `json:"removed"`
	Skipped         int            `json:"skipped"`
	IgnoredDirs     int            `json:"ignored_dirs,omitempty,omitzero"`
	SkippedByReason *SkippedCounts `json:"skipped_by_reason,omitempty"`
}

type IndexResponse struct {
	Status         string         `json:"status" jsonschema:"human-readable result of the index run"`
	Refreshed      RefreshSummary `json:"refreshed" jsonschema:"files added, changed, removed, and skipped by this run; all zero when the index was already current"`
	DBSizeBytes    int64          `json:"db_size_bytes,omitempty,omitzero" jsonschema:"on-disk size of the index database in bytes after maintenance"`
	IndexSensitive bool           `json:"index_sensitive,omitempty,omitzero" jsonschema:"true when sensitive files are explicitly opted into indexing"`
	PurgePending   bool           `json:"purge_pending,omitempty,omitzero" jsonschema:"true when purged sensitive rows still await disk page or WAL reclamation"`
	Warning        string         `json:"warning,omitempty" jsonschema:"non-fatal warning from index maintenance or disk scrubbing"`
}

// SearchResponse is the envelope around a result set. The index metadata leads
// so a caller sees whether the answer came from the tree it is looking at before
// it reads the results. Total counts every matching chunk, so Truncated is a
// statement about the whole match rather than about the returned slice.
type SearchResponse struct {
	Root              string             `json:"root"`
	IndexedAt         string             `json:"indexed_at,omitempty"`
	Stale             bool               `json:"stale,omitempty,omitzero"`
	StaleReason       string             `json:"stale_reason,omitempty"`
	Refreshed         *RefreshSummary    `json:"refreshed,omitempty"`
	Total             int                `json:"total"`
	Truncated         bool               `json:"truncated"`
	IndexSensitive    bool               `json:"index_sensitive,omitempty,omitzero"`
	PurgePending      bool               `json:"purge_pending,omitempty,omitzero"`
	FilteredSensitive int                `json:"filtered_sensitive,omitempty,omitzero"`
	Results           []SearchResultJSON `json:"results"`
}

// SearchResultJSON is one match handed to the caller. Match says whether the
// terms were found in the file's path, its content, or both: a path-only hit
// means the chunk boundary is not necessarily where the interesting code is.
type SearchResultJSON struct {
	Root     string `json:"root"`
	Filepath string `json:"filepath"`
	Chunk    string `json:"chunk"`
	Line     int    `json:"line,omitempty,omitzero"`
	Snippet  string `json:"snippet"`
	Match    string `json:"match"`
	Role     string `json:"role,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	Hash     string `json:"hash,omitempty"`
}

type FilesResponse struct {
	Root        string   `json:"root"`
	Stale       bool     `json:"stale,omitempty,omitzero"`
	StaleReason string   `json:"stale_reason,omitempty"`
	Total       int      `json:"total"`
	Truncated   bool     `json:"truncated"`
	IgnoredDirs int      `json:"ignored_dirs,omitempty,omitzero"`
	Files       []string `json:"files"`
}

type ReadResultJSON struct {
	Root         string `json:"root"`
	Filepath     string `json:"filepath"`
	StartLine    int    `json:"start_line"`
	EndLine      int    `json:"end_line"`
	TotalLines   int    `json:"total_lines"`
	Truncated    bool   `json:"truncated"`
	NextStart    int    `json:"next_start,omitempty,omitzero"`
	Approximate  bool   `json:"approximate,omitempty,omitzero"`
	PartialParse bool   `json:"partial_parse,omitempty,omitzero"`
	Content      string `json:"content"`
	Hash         string `json:"hash"`
}

type BatchReadTarget struct {
	Filepath  string `json:"filepath" jsonschema:"root-relative path (or absolute path inside root)"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"first line, inclusive (default 1)"`
	EndLine   int    `json:"end_line,omitempty" jsonschema:"last line, inclusive (default 60)"`
	Numbered  bool   `json:"numbered,omitempty" jsonschema:"prefix lines with 1-based line numbers (default false)"`
	Symbol    string `json:"symbol,omitempty" jsonschema:"bare or qualified symbol name (mutually exclusive with start_line/end_line)"`
}

type BatchReadResultJSON struct {
	Root           string            `json:"root"`
	Truncated      bool              `json:"truncated"`
	TotalBytes     int               `json:"total_bytes"`
	Results        []ReadResultJSON  `json:"results"`
	OmittedTargets []BatchReadTarget `json:"omitted_targets,omitempty"`
}

type MapSymbolEntry struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Signature  string `json:"signature,omitempty"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	NameLine   int    `json:"name_line"`
	NameColumn int    `json:"name_column"`
}

type MapFileEntry struct {
	Filepath     string           `json:"filepath"`
	Language     string           `json:"language"`
	Kind         string           `json:"kind"`
	Hash         string           `json:"hash"`
	Approximate  bool             `json:"approximate,omitempty,omitzero"`
	PartialParse bool             `json:"partial_parse,omitempty,omitzero"`
	Symbols      []MapSymbolEntry `json:"symbols,omitempty"`
}

type MapResultJSON struct {
	Root        string         `json:"root"`
	FilesShown  int            `json:"files_shown"`
	FilesTotal  int            `json:"files_total"`
	Truncated   bool           `json:"truncated"`
	IgnoredDirs int            `json:"ignored_dirs,omitempty,omitzero"`
	Files       []MapFileEntry `json:"files"`
}

type OutlineResultJSON struct {
	Root         string           `json:"root"`
	Filepath     string           `json:"filepath"`
	Language     string           `json:"language"`
	TotalLines   int              `json:"total_lines"`
	Engine       string           `json:"engine"`
	Approximate  bool             `json:"approximate"`
	PartialParse bool             `json:"partial_parse"`
	Truncated    bool             `json:"truncated"`
	Hash         string           `json:"hash"`
	Symbols      []outline.Symbol `json:"symbols"`
}

type EditItem struct {
	Old        string `json:"old" jsonschema:"exact text block to replace"`
	New        string `json:"new" jsonschema:"replacement text"`
	Occurrence int    `json:"occurrence,omitempty" jsonschema:"1-based match index (0=unique)"`
}

type EditApplied struct {
	Index    int `json:"index" jsonschema:"0-based edit index"`
	OldLines int `json:"old_lines" jsonschema:"replaced line count"`
	NewLines int `json:"new_lines" jsonschema:"written line count"`
}

type EditResultJSON struct {
	Status        string        `json:"status" jsonschema:"result status"`
	Message       string        `json:"message" jsonschema:"edit details"`
	Hash          string        `json:"hash,omitempty" jsonschema:"new file SHA-256 hash"`
	EditsApplied  []EditApplied `json:"edits_applied,omitempty" jsonschema:"per-edit line counts"`
	Diff          string        `json:"diff,omitempty" jsonschema:"unified diff (max 2 KB)"`
	DiffTruncated bool          `json:"diff_truncated,omitempty,omitzero" jsonschema:"true if diff was capped"`
	ReindexFailed bool          `json:"reindex_failed,omitempty,omitzero" jsonschema:"true if post-write reindex failed"`
	ReindexError  string        `json:"reindex_error,omitempty" jsonschema:"post-write reindex error"`
}

type OrphanDatabase struct {
	DBPath       string `json:"db_path"`
	RecordedRoot string `json:"recorded_root"`
	SizeBytes    int64  `json:"size_bytes"`
	Pruned       bool   `json:"pruned"`
}

type StatusResponse struct {
	Root            string           `json:"root"`
	DBPath          string           `json:"db_path"`
	DBSizeBytes     int64            `json:"db_size_bytes"`
	DBMode          string           `json:"db_mode"`
	SchemaVersion   string           `json:"schema_version"`
	IndexedAt       string           `json:"indexed_at,omitempty"`
	FilesIndexed    int              `json:"files_indexed"`
	ChunksIndexed   int              `json:"chunks_indexed"`
	IndexSensitive  bool             `json:"index_sensitive"`
	PurgePending    bool             `json:"purge_pending"`
	IgnoreSources   []string         `json:"ignore_sources"`
	IgnoredDirs     int              `json:"ignored_dirs"`
	SkippedByReason *SkippedCounts   `json:"skipped_by_reason,omitempty"`
	InstallMode     string           `json:"install_mode,omitempty"`
	OrphanDatabases []OrphanDatabase `json:"orphan_databases,omitempty"`
	Warning         string           `json:"warning,omitempty"`
}
