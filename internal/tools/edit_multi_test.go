package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
)

func setupEditWorkspace(t *testing.T, files map[string]string) (string, *sqlx.DB) {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	db, err := database.Open(filepath.Join(root, config.DBFile), database.OpenOptions{
		Chunking: indexer.Chunking(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	_, err = indexer.IndexProjectWithOptions(db, root, indexer.IndexOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
	})
	require.NoError(t, err)
	return root, db
}

func TestPerformMultiEditAtomicAndDiff(t *testing.T) {
	src := strings.Join([]string{
		"package sample",
		"",
		"func Alpha() int {",
		"\treturn 1",
		"}",
		"",
		"func Beta() int {",
		"\treturn 2",
		"}",
		"",
		"func Gamma() int {",
		"\treturn 2",
		"}",
		"",
		"func Delta() string {",
		"\treturn \"old\"",
		"}",
	}, "\n") + "\n"

	root, db := setupEditWorkspace(t, map[string]string{"sample.go": src})

	// Apply 3 disjoint edits out of file order, including occurrence=2 on duplicated block.
	res, err := PerformEditWithOptions(context.Background(), db, root, "sample.go", 0, 0, "", "", EditOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Edits: []domain.EditItem{
			{Old: "\treturn \"old\"", New: "\treturn \"new\"\n\t// updated"},
			{Old: "\treturn 1", New: "\treturn 10"},
			{Old: "\treturn 2", New: "\treturn 20", Occurrence: 2},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "success", res.Status)
	assert.NotEmpty(t, res.Hash)
	assert.False(t, res.DiffTruncated)
	assert.Contains(t, res.Diff, "--- a/sample.go")
	assert.Contains(t, res.Diff, "+++ b/sample.go")
	assert.Contains(t, res.Diff, "-\treturn 1")
	assert.Contains(t, res.Diff, "+\treturn 10")
	assert.Contains(t, res.Diff, "+\t// updated")

	require.Len(t, res.EditsApplied, 3)
	assert.Equal(t, domain.EditApplied{Index: 0, OldLines: 1, NewLines: 2}, res.EditsApplied[0])
	assert.Equal(t, domain.EditApplied{Index: 1, OldLines: 1, NewLines: 1}, res.EditsApplied[1])
	assert.Equal(t, domain.EditApplied{Index: 2, OldLines: 1, NewLines: 1}, res.EditsApplied[2])

	updated, err := os.ReadFile(filepath.Join(root, "sample.go"))
	require.NoError(t, err)
	assert.Equal(t, res.Hash, indexer.ContentHash(updated))
	assert.Contains(t, string(updated), "func Beta() int {\n\treturn 2\n}")
	assert.Contains(t, string(updated), "func Gamma() int {\n\treturn 20\n}")
	assert.Contains(t, string(updated), "\treturn \"new\"\n\t// updated")

	// Verify single reindex updated FTS index.
	searchRes, err := PerformSearch(db, root, "updated", SearchOptions{NoRefresh: true})
	require.NoError(t, err)
	assert.Equal(t, 1, searchRes.Total)

	// Chained hash verification works on subsequent multi-edit.
	res2, err := PerformEditWithOptions(context.Background(), db, root, "sample.go", 0, 0, "", res.Hash, EditOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Edits: []domain.EditItem{
			{Old: "\treturn 10", New: "\treturn 11"},
		},
	})
	require.NoError(t, err)
	assert.NotEqual(t, res.Hash, res2.Hash)
}

func TestPerformMultiEditCRLFPreservation(t *testing.T) {
	src := "line1\r\nline2\r\nline3\r\n"
	root, db := setupEditWorkspace(t, map[string]string{"win.txt": src})

	res, err := PerformEditWithOptions(context.Background(), db, root, "win.txt", 0, 0, "", "", EditOptions{
		Edits: []domain.EditItem{
			{Old: "line1", New: "LINE1"},
			{Old: "line3", New: "LINE3"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "success", res.Status)

	got, err := os.ReadFile(filepath.Join(root, "win.txt"))
	require.NoError(t, err)
	assert.Equal(t, "LINE1\r\nline2\r\nLINE3\r\n", string(got))
}

func TestPerformMultiEditAllOrNothingFailures(t *testing.T) {
	src := "alpha\nbeta\ngamma\nbeta\n"
	root, db := setupEditWorkspace(t, map[string]string{"doc.txt": src})
	origHash := indexer.ContentHash([]byte(src))

	cases := []struct {
		name    string
		newArg  string
		hash    string
		opts    EditOptions
		wantErr string
	}{
		{
			name:    "combine with OldContent",
			opts:    EditOptions{OldContent: "alpha", Edits: []domain.EditItem{{Old: "alpha", New: "x"}}},
			wantErr: "cannot combine --edits",
		},
		{
			name:    "combine with HasRange",
			opts:    EditOptions{HasRange: true, Edits: []domain.EditItem{{Old: "alpha", New: "x"}}},
			wantErr: "cannot combine --edits",
		},
		{
			name:    "combine with newContent",
			newArg:  "extra",
			opts:    EditOptions{Edits: []domain.EditItem{{Old: "alpha", New: "x"}}},
			wantErr: "cannot combine --edits",
		},
		{
			name:    "combine with top-level Occurrence",
			opts:    EditOptions{Occurrence: 1, Edits: []domain.EditItem{{Old: "alpha", New: "x"}}},
			wantErr: "cannot combine --edits",
		},
		{
			name:    "empty old",
			opts:    EditOptions{Edits: []domain.EditItem{{Old: "", New: "x"}}},
			wantErr: "edit[0]: old content cannot be empty",
		},
		{
			name:    "negative occurrence",
			opts:    EditOptions{Edits: []domain.EditItem{{Old: "alpha", New: "x", Occurrence: -1}}},
			wantErr: "edit[0]: occurrence must be >= 0",
		},
		{
			name:    "truncation marker in replacement",
			opts:    EditOptions{Edits: []domain.EditItem{{Old: "alpha", New: "x" + config.TruncationMarker}}},
			wantErr: "truncation marker",
		},
		{
			name:    "stale hash",
			hash:    "0000deadbeef",
			opts:    EditOptions{Edits: []domain.EditItem{{Old: "alpha", New: "x"}}},
			wantErr: "changed since it was read",
		},
		{
			name: "second item missing leaves disk untouched",
			hash: origHash,
			opts: EditOptions{Edits: []domain.EditItem{
				{Old: "alpha", New: "ALPHA"},
				{Old: "missing", New: "MISSING"},
			}},
			wantErr: "edit[1]: old content not found",
		},
		{
			name: "ambiguous item without occurrence",
			opts: EditOptions{Edits: []domain.EditItem{
				{Old: "alpha", New: "ALPHA"},
				{Old: "beta", New: "BETA"},
			}},
			wantErr: "edit[1]: old content matched 2 locations",
		},
		{
			name: "occurrence out of range",
			opts: EditOptions{Edits: []domain.EditItem{
				{Old: "beta", New: "BETA", Occurrence: 5},
			}},
			wantErr: "occurrence 5 out of range",
		},
		{
			name: "overlapping spans rejected",
			opts: EditOptions{Edits: []domain.EditItem{
				{Old: "alpha\nbeta", New: "X"},
				{Old: "beta\ngamma", New: "Y"},
			}},
			wantErr: "overlap in doc.txt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PerformEditWithOptions(context.Background(), db, root, "doc.txt", 0, 0, tc.newArg, tc.hash, tc.opts)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)

			disk, readErr := os.ReadFile(filepath.Join(root, "doc.txt"))
			require.NoError(t, readErr)
			assert.Equal(t, src, string(disk), "failed multi-edit must not mutate disk")
		})
	}
}

func TestPerformEditDiffTruncationAndLargeFallback(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 120; i++ {
		b.WriteString("line_")
		b.WriteString(strings.Repeat("x", 40))
		b.WriteString("\n")
	}
	src := b.String()
	root, db := setupEditWorkspace(t, map[string]string{"big.txt": src})
	hash := indexer.ContentHash([]byte(src))

	// Replace 80 lines so the unified diff exceeds 2048 bytes.
	var repl strings.Builder
	for i := 1; i <= 80; i++ {
		if i > 1 {
			repl.WriteByte('\n')
		}
		repl.WriteString("changed_")
		repl.WriteString(strings.Repeat("y", 40))
	}

	res, err := PerformEdit(db, root, "big.txt", 1, 80, repl.String(), hash, config.DefaultIgnoredDirs)
	require.NoError(t, err)
	assert.True(t, res.DiffTruncated)
	assert.LessOrEqual(t, len(res.Diff), config.MaxEditDiffBytes)
	assert.NotEmpty(t, res.Diff)
	assert.False(t, strings.HasSuffix(res.Diff, "\n"), "diff truncated on whole-line boundary")
	require.Len(t, res.EditsApplied, 1)
	assert.Equal(t, 80, res.EditsApplied[0].OldLines)
	assert.Equal(t, 80, res.EditsApplied[0].NewLines)

	// No-op diff returns empty diff and DiffTruncated=false.
	noopDiff, noopTrunc := buildUnifiedDiff("a.txt", "hello\nworld", "hello\nworld")
	assert.Empty(t, noopDiff)
	assert.False(t, noopTrunc)

	// Huge >2000-line diff hits bounded fallback without quadratic blowup.
	hugeOld := strings.Repeat("old_line\n", 2100)
	hugeNew := strings.Repeat("new_line\n", 2100)
	hugeDiff, hugeTrunc := buildUnifiedDiff("huge.txt", hugeOld, hugeNew)
	assert.True(t, hugeTrunc)
	assert.LessOrEqual(t, len(hugeDiff), config.MaxEditDiffBytes)
}

func TestPerformEditMismatchDiagnostics(t *testing.T) {
	pySrc := strings.Join([]string{
		"def compute(x):",
		"    if x > 0:",
		"        return x * 2",
		"    return 0",
		"",
		"def other():",
		"    return 1",
	}, "\n") + "\n"

	root, db := setupEditWorkspace(t, map[string]string{
		"app.py":   pySrc,
		"long.txt": "  " + strings.Repeat("z", 700) + "\n",
	})

	t.Run("tabs vs spaces on indent-sensitive python", func(t *testing.T) {
		_, err := PerformEditWithOptions(context.Background(), db, root, "app.py", 0, 0, "pass", "", EditOptions{
			OldContent: "\tif x > 0:\n\t\treturn x * 2",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "old content not found in app.py")
		assert.Contains(t, err.Error(), "lines 2-3")
		assert.Contains(t, err.Error(), "tabs vs. spaces indentation mismatch")
		assert.Contains(t, err.Error(), "L2:     if x > 0:")

		got, readErr := os.ReadFile(filepath.Join(root, "app.py"))
		require.NoError(t, readErr)
		assert.Equal(t, pySrc, string(got))
	})

	t.Run("spaces count mismatch", func(t *testing.T) {
		_, err := PerformEditWithOptions(context.Background(), db, root, "app.py", 0, 0, "pass", "", EditOptions{
			OldContent: "  if x > 0:\n    return x * 2",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "whitespace or indentation mismatch")
	})

	t.Run("single-line drift", func(t *testing.T) {
		_, err := PerformEditWithOptions(context.Background(), db, root, "app.py", 0, 0, "pass", "", EditOptions{
			OldContent: "return x * 2 // extra",
		})
		require.Error(t, err)
		// Substring / no match still returns cleanly without mutating disk.
		assert.Contains(t, err.Error(), "old content not found in app.py")
	})

	t.Run("single-line case drift candidate", func(t *testing.T) {
		_, err := PerformEditWithOptions(context.Background(), db, root, "app.py", 0, 0, "pass", "", EditOptions{
			OldContent: "COMPUTE",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "line 1")
		assert.Contains(t, err.Error(), "single-line drift")
	})

	t.Run("partial block drift", func(t *testing.T) {
		_, err := PerformEditWithOptions(context.Background(), db, root, "app.py", 0, 0, "pass", "", EditOptions{
			OldContent: "    if x > 0:\n        return x * 999",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "lines 2-3")
		assert.Contains(t, err.Error(), "partial block match")
	})

	t.Run("no similar lines", func(t *testing.T) {
		_, err := PerformEditWithOptions(context.Background(), db, root, "app.py", 0, 0, "pass", "", EditOptions{
			OldContent: "completely_unrelated_symbol_xyz",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no similar lines found")
	})

	t.Run("excerpt capped at 512 bytes", func(t *testing.T) {
		_, err := PerformEditWithOptions(context.Background(), db, root, "long.txt", 0, 0, "x", "", EditOptions{
			OldContent: "\t" + strings.Repeat("z", 700),
		})
		require.Error(t, err)
		parts := strings.SplitN(err.Error(), "\n", 2)
		require.Len(t, parts, 2)
		assert.LessOrEqual(t, len(parts[1]), config.MaxEditDiagnosticBytes)
		assert.True(t, strings.HasSuffix(parts[1], "..."))
	})
}

func TestPerformMultiEditPostWriteReindexFailure(t *testing.T) {
	root, db := setupEditWorkspace(t, map[string]string{"main.go": "package main\nfunc A() {}\nfunc B() {}\n"})

	origReindex := reindexFileContent
	reindexFileContent = func(*sqlx.DB, string, string, []byte, indexer.IndexOptions) error {
		return errors.New("simulated busy")
	}
	defer func() { reindexFileContent = origReindex }()

	res, err := PerformEditWithOptions(context.Background(), db, root, "main.go", 0, 0, "", "", EditOptions{
		Edits: []domain.EditItem{
			{Old: "func A() {}", New: "func A1() {}"},
			{Old: "func B() {}", New: "func B1() {}"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "success", res.Status)
	assert.True(t, res.ReindexFailed)
	assert.Contains(t, res.ReindexError, "simulated busy")
	require.Len(t, res.EditsApplied, 2)
	assert.NotEmpty(t, res.Diff)
	assert.NotEmpty(t, res.Hash)
}

func TestEditDiffAndDiagnosticsEdgeCases(t *testing.T) {
	// Deletion (New: "") covers countEditLines("") == 0 and deletion-only Myers path.
	root, db := setupEditWorkspace(t, map[string]string{
		"del.go":  "package main\nvar a = 1\nvar b = 2\n",
		"cand.go": "  target()\n  target()\n  target()\n  target()\n\n  blockA\n  blockB\n  blockC\n",
	})

	res, err := PerformEditWithOptions(context.Background(), db, root, "del.go", 0, 0, "", "", EditOptions{
		Edits: []domain.EditItem{{Old: "var a = 1\n", New: ""}},
	})
	require.NoError(t, err)
	require.Len(t, res.EditsApplied, 1)
	assert.Equal(t, 0, res.EditsApplied[0].NewLines)

	// Pure insertion covers insertion-only Myers path.
	insDiff, insTrunc := buildUnifiedDiff("ins.go", "a\nc", "a\nb\nc")
	assert.False(t, insTrunc)
	assert.Contains(t, insDiff, "+b")

	// Single line exceeding 2048 bytes truncates at the preceding whole-line boundary.
	longDiff, longTrunc := buildUnifiedDiff("wide.txt", strings.Repeat("a", 2200), strings.Repeat("b", 2200))
	assert.True(t, longTrunc)
	assert.LessOrEqual(t, len(longDiff), config.MaxEditDiffBytes)

	// 4+ single-line trimmed matches caps candidates at 3.
	_, err = PerformEditWithOptions(context.Background(), db, root, "cand.go", 0, 0, "x", "", EditOptions{
		OldContent: "\ttarget()",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "line 1, line 2, line 3")

	// Multi-line block with >1 overlapping windows exercises candidate overlap deduplication.
	_, err = PerformEditWithOptions(context.Background(), db, root, "cand.go", 0, 0, "x", "", EditOptions{
		OldContent: "\tblockA\n\tblockB\n\tmissing",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "partial block match")

	// Whitespace-only single-line old content returns no similar lines.
	_, err = PerformEditWithOptions(context.Background(), db, root, "cand.go", 0, 0, "x", "", EditOptions{
		OldContent: "   \t  ",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no similar lines found")
}
