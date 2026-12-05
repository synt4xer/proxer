package tools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/filelock"
	"github.com/synt4xer/proxer/internal/indexer"
)

// reindexFileContent is overridden in tests to simulate post-write reindex failures.
var reindexFileContent = indexer.ReindexFileContentWithOptions

// editLockTimeout bounds how long an edit waits for another proxer writer to
// release the project lock before failing, so a stuck peer cannot hang an agent.
const editLockTimeout = 10 * time.Second

type EditOptions struct {
	IgnoredDirs      []string
	IndexSensitive   bool
	CustomExtensions map[string]config.FileKind
	CustomExactNames map[string]config.FileKind
	OldContent       string
	Occurrence       int
	HasRange         bool
	Edits            []domain.EditItem
}

// PerformEdit replaces a line range in a file and reindexes it. The path is
// resolved against root, matching PerformRead, so a harness that spawns proxer
// elsewhere still edits the file the agent is looking at. When expectedHash is
// non-empty it must match the file's current content hash; a mismatch means the
// file changed after it was read, and the edit is refused. ignoredDirs is the
// project's skip list, so editing a file inside an ignored directory does not
// add it back to the index.
func PerformEdit(db *sqlx.DB, root, path string, startLine, endLine int, newContent, expectedHash string, ignoredDirs []string) (domain.EditResultJSON, error) {
	return PerformEditWithOptions(context.Background(), db, root, path, startLine, endLine, newContent, expectedHash, EditOptions{
		IgnoredDirs: ignoredDirs,
	})
}

// PerformEditWithOptions replaces a line range, an anchor block (opts.OldContent),
// or multiple disjoint anchor blocks (opts.Edits) in a single existing file after
// verifying hash and DB writability, writes atomically, and reports any post-write
// reindex failure non-fatally.
func PerformEditWithOptions(ctx context.Context, db *sqlx.DB, root, path string, startLine, endLine int, newContent, expectedHash string, opts EditOptions) (domain.EditResultJSON, error) {
	if len(opts.Edits) > 0 {
		if opts.OldContent != "" || opts.HasRange || newContent != "" || opts.Occurrence != 0 {
			return domain.EditResultJSON{}, fmt.Errorf("cannot combine --edits with --old, --start/--end, --occurrence, or replacement content")
		}
		for i, item := range opts.Edits {
			if item.Old == "" {
				return domain.EditResultJSON{}, fmt.Errorf("edit[%d]: old content cannot be empty", i)
			}
			if item.Occurrence < 0 {
				return domain.EditResultJSON{}, fmt.Errorf("edit[%d]: occurrence must be >= 0, got %d", i, item.Occurrence)
			}
			if strings.Contains(item.New, config.TruncationMarker) {
				return domain.EditResultJSON{}, fmt.Errorf("refusing to edit '%s': edit[%d] replacement content contains truncation marker %q", path, i, config.TruncationMarker)
			}
		}
	} else {
		if opts.OldContent != "" && opts.HasRange {
			return domain.EditResultJSON{}, fmt.Errorf("cannot combine --old anchor mode with --start/--end line range")
		}
		if opts.Occurrence < 0 {
			return domain.EditResultJSON{}, fmt.Errorf("occurrence must be >= 0, got %d", opts.Occurrence)
		}
		if opts.OldContent == "" && expectedHash == "" {
			return domain.EditResultJSON{}, fmt.Errorf("refusing line-range edit on '%s': --hash is required in line-range mode", path)
		}
		if strings.Contains(newContent, config.TruncationMarker) {
			return domain.EditResultJSON{}, fmt.Errorf("refusing to edit '%s': replacement content contains truncation marker %q", path, config.TruncationMarker)
		}
	}

	resolved, err := resolvePath(root, path)
	if err != nil {
		return domain.EditResultJSON{}, err
	}

	if _, err := os.Stat(resolved); os.IsNotExist(err) {
		return domain.EditResultJSON{}, fmt.Errorf("file '%s' not found", path)
	}

	// Serialize the whole read-hash-check-write cycle across processes. The
	// hash guard is only meaningful if no other writer can land between the
	// check and the rename, so the lock is taken before the file is read.
	lock, err := filelock.Acquire(root, editLockTimeout)
	if err != nil {
		return domain.EditResultJSON{}, fmt.Errorf("failed to acquire write lock: %w", err)
	}
	defer lock.Release()

	contentBytes, err := os.ReadFile(resolved)
	if err != nil {
		return domain.EditResultJSON{}, fmt.Errorf("failed to read file: %w", err)
	}

	if expectedHash != "" {
		if current := indexer.ContentHash(contentBytes); current != expectedHash {
			return domain.EditResultJSON{}, fmt.Errorf("file '%s' changed since it was read (current hash %s). Read it again before editing", path, current)
		}
	}

	var finalBytes []byte
	var beforeNorm, afterNorm string
	var editsApplied []domain.EditApplied
	var msg string

	switch {
	case len(opts.Edits) > 0:
		finalBytes, beforeNorm, afterNorm, editsApplied, _, _, err = applyMultiEdit(path, contentBytes, opts.Edits)
		if err != nil {
			return domain.EditResultJSON{}, err
		}
		msg = fmt.Sprintf("Successfully applied %d edit(s) to %s", len(editsApplied), path)
	case opts.OldContent != "":
		var editStartLine, editEndLine int
		finalBytes, beforeNorm, afterNorm, editsApplied, editStartLine, editEndLine, err = applyMultiEdit(path, contentBytes, []domain.EditItem{{
			Old:        opts.OldContent,
			New:        newContent,
			Occurrence: opts.Occurrence,
		}})
		if err != nil {
			return domain.EditResultJSON{}, err
		}
		// Compute single-edit line range for message parity.
		_ = editStartLine
		_ = editEndLine
		msg = fmt.Sprintf("Successfully updated %s (lines %d-%d)", path, editStartLine, editEndLine)
	default:
		var editStartLine, editEndLine int
		finalBytes, beforeNorm, afterNorm, editsApplied, editStartLine, editEndLine, err = applyRangeEdit(path, contentBytes, startLine, endLine, newContent)
		if err != nil {
			return domain.EditResultJSON{}, err
		}
		msg = fmt.Sprintf("Successfully updated %s (lines %d-%d)", path, editStartLine, editEndLine)
	}

	if err := database.CheckWritable(ctx, db); err != nil {
		if database.IsReadOnlyError(err) {
			return domain.EditResultJSON{}, fmt.Errorf("refusing to edit '%s': index database is read-only or not writable (%w); set PROXER_DB=<writable-path> to use a writable database", path, err)
		}
		if database.IsBusyError(err) {
			return domain.EditResultJSON{}, fmt.Errorf("refusing to edit '%s': index database is locked by another writer (%w); retry shortly", path, err)
		}
		return domain.EditResultJSON{}, fmt.Errorf("refusing to edit '%s': index database is not writable: %w", path, err)
	}

	if err := writeFileAtomically(resolved, finalBytes); err != nil {
		return domain.EditResultJSON{}, fmt.Errorf("failed to save file: %w", err)
	}

	diff, diffTruncated := buildUnifiedDiff(path, beforeNorm, afterNorm)
	newHash := indexer.ContentHash(finalBytes)
	err = database.WithRetry(database.DefaultRetryConfig, func() error {
		return reindexFileContent(db, root, resolved, finalBytes, indexer.IndexOptions{
			IgnoredDirs:      opts.IgnoredDirs,
			IndexSensitive:   opts.IndexSensitive,
			CustomExtensions: opts.CustomExtensions,
			CustomExactNames: opts.CustomExactNames,
		})
	})
	if err != nil {
		return domain.EditResultJSON{
			Status:        "success",
			Message:       fmt.Sprintf("Saved %d edit(s) in %s on disk, but reindexing failed; run proxer index or wait for the next search refresh to reconcile.", len(editsApplied), path),
			Hash:          newHash,
			EditsApplied:  editsApplied,
			Diff:          diff,
			DiffTruncated: diffTruncated,
			ReindexFailed: true,
			ReindexError:  err.Error(),
		}, nil
	}

	return domain.EditResultJSON{
		Status:        "success",
		Message:       msg,
		Hash:          newHash,
		EditsApplied:  editsApplied,
		Diff:          diff,
		DiffTruncated: diffTruncated,
	}, nil
}

func countEditLines(norm string) int {
	if norm == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(norm, "\n"), "\n") + 1
}

func checkLineWidths(path string, lines []string, startLine, endLine int) error {
	for i := startLine; i <= endLine; i++ {
		if i >= 1 && i <= len(lines) {
			line := strings.TrimSuffix(lines[i-1], "\r")
			if len(line) > config.MaxLineWidth && utf8.RuneCountInString(line) > config.MaxLineWidth {
				return fmt.Errorf("refusing to edit '%s': line %d exceeds %d characters and is truncated by read", path, i, config.MaxLineWidth)
			}
		}
	}
	return nil
}

func applyRangeEdit(path string, contentBytes []byte, startLine, endLine int, newContent string) ([]byte, string, string, []domain.EditApplied, int, int, error) {
	lines := strings.Split(string(contentBytes), "\n")
	totalLines := len(lines)

	if startLine < 1 || startLine > totalLines || endLine < startLine || endLine > totalLines {
		return nil, "", "", nil, 0, 0, fmt.Errorf("invalid line range. The file has %d lines", totalLines)
	}

	if err := checkLineWidths(path, lines, startLine, endLine); err != nil {
		return nil, "", "", nil, 0, 0, err
	}

	prefix := lines[:startLine-1]
	suffix := lines[endLine:]
	cleanNewContent := strings.TrimRight(newContent, "\r\n")

	var finalLines []string
	finalLines = append(finalLines, prefix...)
	finalLines = append(finalLines, cleanNewContent)
	finalLines = append(finalLines, suffix...)

	updated := strings.Join(finalLines, "\n")
	beforeNorm := strings.ReplaceAll(string(contentBytes), "\r\n", "\n")
	afterNorm := strings.ReplaceAll(updated, "\r\n", "\n")
	applied := []domain.EditApplied{{
		Index:    0,
		OldLines: endLine - startLine + 1,
		NewLines: countEditLines(strings.ReplaceAll(cleanNewContent, "\r\n", "\n")),
	}}
	return []byte(updated), beforeNorm, afterNorm, applied, startLine, endLine, nil
}

type anchorMatch struct {
	start     int
	end       int
	startLine int
	endLine   int
}

func findAnchorMatches(normContent, normOld string) []anchorMatch {
	var matches []anchorMatch
	searchFrom := 0
	for {
		idx := strings.Index(normContent[searchFrom:], normOld)
		if idx < 0 {
			break
		}
		absStart := searchFrom + idx
		absEnd := absStart + len(normOld)
		startLine := 1 + strings.Count(normContent[:absStart], "\n")
		endLine := startLine + strings.Count(normOld, "\n")
		matches = append(matches, anchorMatch{
			start:     absStart,
			end:       absEnd,
			startLine: startLine,
			endLine:   endLine,
		})
		searchFrom = absEnd
	}
	return matches
}

type resolvedEdit struct {
	index     int
	start     int
	end       int
	startLine int
	endLine   int
	normNew   string
}

func applyMultiEdit(path string, contentBytes []byte, edits []domain.EditItem) ([]byte, string, string, []domain.EditApplied, int, int, error) {
	hasCRLF := bytes.Contains(contentBytes, []byte("\r\n"))
	normContent := strings.ReplaceAll(string(contentBytes), "\r\n", "\n")
	lines := strings.Split(normContent, "\n")

	resolved := make([]resolvedEdit, 0, len(edits))
	applied := make([]domain.EditApplied, 0, len(edits))

	for i, item := range edits {
		normOld := strings.ReplaceAll(item.Old, "\r\n", "\n")
		normNew := strings.ReplaceAll(item.New, "\r\n", "\n")

		matches := findAnchorMatches(normContent, normOld)
		if len(matches) == 0 {
			diagErr := diagnoseAnchorMismatch(path, normContent, normOld)
			if len(edits) > 1 {
				return nil, "", "", nil, 0, 0, fmt.Errorf("edit[%d]: %w", i, diagErr)
			}
			return nil, "", "", nil, 0, 0, diagErr
		}
		if len(matches) > 1 && item.Occurrence == 0 {
			lineStrs := make([]string, len(matches))
			for j, m := range matches {
				lineStrs[j] = strconv.Itoa(m.startLine)
			}
			prefix := ""
			if len(edits) > 1 {
				prefix = fmt.Sprintf("edit[%d]: ", i)
			}
			return nil, "", "", nil, 0, 0, fmt.Errorf("%sold content matched %d locations in %s at lines [%s]; pass --occurrence or a more specific block", prefix, len(matches), path, strings.Join(lineStrs, ", "))
		}

		targetIdx := 0
		if item.Occurrence > 0 {
			if item.Occurrence > len(matches) {
				prefix := ""
				if len(edits) > 1 {
					prefix = fmt.Sprintf("edit[%d]: ", i)
				}
				return nil, "", "", nil, 0, 0, fmt.Errorf("%soccurrence %d out of range: old content matched %d location(s) in %s", prefix, item.Occurrence, len(matches), path)
			}
			targetIdx = item.Occurrence - 1
		}

		m := matches[targetIdx]
		if err := checkLineWidths(path, lines, m.startLine, m.endLine); err != nil {
			return nil, "", "", nil, 0, 0, err
		}

		resolved = append(resolved, resolvedEdit{
			index:     i,
			start:     m.start,
			end:       m.end,
			startLine: m.startLine,
			endLine:   m.endLine,
			normNew:   normNew,
		})
		applied = append(applied, domain.EditApplied{
			Index:    i,
			OldLines: countEditLines(normOld),
			NewLines: countEditLines(normNew),
		})
	}

	// Check for overlapping spans in ascending offset order.
	byStart := slices.Clone(resolved)
	slices.SortStableFunc(byStart, func(a, b resolvedEdit) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	for i := 1; i < len(byStart); i++ {
		prev := byStart[i-1]
		curr := byStart[i]
		if prev.end > curr.start {
			return nil, "", "", nil, 0, 0, fmt.Errorf("edits %d (lines %d-%d) and %d (lines %d-%d) overlap in %s",
				prev.index, prev.startLine, prev.endLine,
				curr.index, curr.startLine, curr.endLine, path)
		}
	}

	// Apply in descending offset order so earlier offsets stay valid.
	byDesc := slices.Clone(resolved)
	slices.SortStableFunc(byDesc, func(a, b resolvedEdit) int {
		return b.start - a.start
	})
	updated := normContent
	for _, e := range byDesc {
		updated = updated[:e.start] + e.normNew + updated[e.end:]
	}

	finalNorm := updated
	if hasCRLF {
		updated = strings.ReplaceAll(updated, "\n", "\r\n")
	}

	firstStart := resolved[0].startLine
	firstNewEnd := resolved[0].startLine + strings.Count(resolved[0].normNew, "\n")
	return []byte(updated), normContent, finalNorm, applied, firstStart, firstNewEnd, nil
}

// writeFileAtomically replaces path through a temporary file in the same
// directory. A plain write truncates first, so a second process that reads while
// the write is in flight sees a partial file and can splice garbage into it.
// The rename makes the new content appear in one step.
//
// Two processes editing the same file are serialized by the caller's lock, so
// the check-then-write cycle cannot interleave; this function only guarantees
// that no reader ever observes a half-written file.
func writeFileAtomically(path string, content []byte) error {
	// A symlink is edited through its target, so the link itself must survive
	// the replacement.
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}

	info, err := os.Stat(target)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".proxer-edit-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, info.Mode().Perm()); err != nil {
		return err
	}

	return os.Rename(tmpName, target)
}
