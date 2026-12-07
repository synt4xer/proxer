package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
)

func TestPerformOutline_AgentAsksAboutMissingOrEscapingFiles(t *testing.T) {
	root := t.TempDir()

	t.Run("file deleted since last search", func(t *testing.T) {
		_, err := PerformOutline(root, "gone.go")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
	t.Run("path escaping the project root is rejected", func(t *testing.T) {
		_, err := PerformOutline(root, "../etc/passwd")
		require.Error(t, err)
	})
	t.Run("path pointing at a directory cannot be opened", func(t *testing.T) {
		require.NoError(t, os.Mkdir(filepath.Join(root, "pkg"), 0o755))
		_, err := PerformOutline(root, "pkg")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to open file")
	})
	t.Run("empty file yields an empty symbol list instead of nil", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "empty.txt"), nil, 0o644))
		out, err := PerformOutline(root, "empty.txt")
		require.NoError(t, err)
		assert.NotNil(t, out.Symbols)
		assert.Empty(t, out.Symbols)
		assert.Zero(t, out.TotalLines)
	})
}

func TestPerformReadSymbol_RejectsUnusableRequests(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n\nfunc Run() {}\n"), 0o644))

	tests := []struct {
		name    string
		path    string
		symbol  string
		wantErr string
	}{
		{"blank symbol name", "a.go", "", "symbol cannot be empty"},
		{"file removed", "missing.go", "Run", "not found"},
		{"path outside root", "../a.go", "Run", ""},
		{"directory instead of file", ".", "Run", "failed to open file"},
		{"symbol does not exist", "a.go", "Nope", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PerformReadSymbol(root, tt.path, tt.symbol, ReadOptions{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestCountLines_HandlesFilesWithAndWithoutTrailingNewline(t *testing.T) {
	assert.Equal(t, 0, countLines(nil))
	assert.Equal(t, 2, countLines([]byte("a\nb\n")))
	assert.Equal(t, 2, countLines([]byte("a\nb")))
}

func TestPerformEdit_RefusesUnsafeRequestsBeforeTouchingDisk(t *testing.T) {
	original := "line1\nline2\nline3\n"
	root, db := setupEditWorkspace(t, map[string]string{"app.go": original})
	hash := readHash(t, root, "app.go")
	marker := config.TruncationMarker

	tests := []struct {
		name    string
		path    string
		start   int
		end     int
		content string
		hash    string
		opts    EditOptions
		wantErr string
	}{
		{
			name: "anchor mode combined with a line range", path: "app.go", start: 1, end: 1,
			content: "x", hash: hash, wantErr: "cannot combine",
			opts: EditOptions{OldContent: "line1", HasRange: true},
		},
		{
			name: "negative occurrence index", path: "app.go", content: "x", hash: hash,
			opts: EditOptions{OldContent: "line1", Occurrence: -1}, wantErr: "occurrence must be >= 0",
		},
		{
			name: "line-range edit without a hash guard", path: "app.go", start: 1, end: 1,
			content: "x", wantErr: "--hash is required",
		},
		{
			name: "replacement copied from a truncated read", path: "app.go", start: 1, end: 1,
			content: "ok " + marker, hash: hash, wantErr: "truncation marker",
		},
		{
			name: "multi-edit item copied from a truncated read", path: "app.go", hash: hash,
			opts:    EditOptions{Edits: []domain.EditItem{{Old: "line1", New: "a" + marker}}},
			wantErr: "truncation marker",
		},
		{
			name: "target file does not exist", path: "nope.go", start: 1, end: 1,
			content: "x", hash: hash, wantErr: "not found",
		},
		{
			name: "target escapes the project root", path: "../app.go", start: 1, end: 1,
			content: "x", hash: hash,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PerformEditWithOptions(t.Context(), db, root, tt.path, tt.start, tt.end, tt.content, tt.hash, tt.opts)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)

			got, rerr := os.ReadFile(filepath.Join(root, "app.go"))
			require.NoError(t, rerr)
			assert.Equal(t, original, string(got), "rejected edit must leave the file untouched")
		})
	}
}

func TestPerformEdit_StaleHashIsRejectedAfterConcurrentChange(t *testing.T) {
	root, db := setupEditWorkspace(t, map[string]string{"cfg.go": "a\nb\n"})
	staleHash := readHash(t, root, "cfg.go")

	require.NoError(t, os.WriteFile(filepath.Join(root, "cfg.go"), []byte("a\nb\nc\n"), 0o644))

	_, err := PerformEdit(db, root, "cfg.go", 1, 1, "z", staleHash, nil)
	require.Error(t, err)

	got, rerr := os.ReadFile(filepath.Join(root, "cfg.go"))
	require.NoError(t, rerr)
	assert.Equal(t, "a\nb\nc\n", string(got))
}

func TestWriteFileAtomically_FailsCleanlyWhenDirectoryIsMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-dir", "f.go")
	err := writeFileAtomically(missing, []byte("x"))
	require.Error(t, err)
}

func readHash(t *testing.T, root, path string) string {
	t.Helper()
	res, err := PerformRead(root, path, 1, 1)
	require.NoError(t, err)
	return res.Hash
}

func TestPerformEdit_MultiEditOccurrenceBeyondMatchesIsRejected(t *testing.T) {
	root, db := setupEditWorkspace(t, map[string]string{"dup.go": "x := 1\nx := 1\n"})

	_, err := PerformEditWithOptions(t.Context(), db, root, "dup.go", 0, 0, "", "", EditOptions{
		Edits: []domain.EditItem{
			{Old: "x := 1", New: "y := 1", Occurrence: 1},
			{Old: "x := 1", New: "z := 1", Occurrence: 3},
		},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "edit[1]")
	assert.Contains(t, err.Error(), "out of range")
	got, _ := os.ReadFile(filepath.Join(root, "dup.go"))
	assert.Equal(t, "x := 1\nx := 1\n", string(got), "batch must be all-or-nothing")
}

func TestWriteFileAtomically_KeepsSymlinkAndPermissions(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.sh")
	link := filepath.Join(dir, "link.sh")
	require.NoError(t, os.WriteFile(target, []byte("old\n"), 0o755))
	require.NoError(t, os.Symlink(target, link))

	require.NoError(t, writeFileAtomically(link, []byte("new\n")))

	fi, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotZero(t, fi.Mode()&os.ModeSymlink, "symlink must survive the edit")
	got, _ := os.ReadFile(target)
	assert.Equal(t, "new\n", string(got))
	st, _ := os.Stat(target)
	assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())
}

func TestWriteFileAtomically_FailsWhenTargetIsMissingOrDirectoryIsReadOnly(t *testing.T) {
	assert.Error(t, writeFileAtomically(filepath.Join(t.TempDir(), "nope.go"), []byte("x")))

	if os.Geteuid() == 0 {
		t.Skip("permission bits are not enforced for root")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "f.go")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o644))
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	require.Error(t, writeFileAtomically(path, []byte("new")))
	got, _ := os.ReadFile(path)
	assert.Equal(t, "old", string(got))
}

func TestBuildUnifiedDiff_InterleavedEditsKeepUnchangedLinesAsContext(t *testing.T) {
	before := "a\nb\nc\nd\ne\nf\ng"
	after := "a\nB\nc\nd\nE\nf\nG"

	d, _ := buildUnifiedDiff("m.go", before, after)

	for _, want := range []string{"-b", "+B", "-e", "+E", "-g", "+G", " c"} {
		assert.Contains(t, d, want)
	}
}
