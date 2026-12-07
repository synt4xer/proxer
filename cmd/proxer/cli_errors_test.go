package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_AgentMistakesProduceClearErrorsAndNonZeroExit(t *testing.T) {
	root := setupFixtureRoot(t)
	require.Equal(t, 0, func() int { c, _, _ := runCLI([]string{"--root", root, "index"}, ""); return c }())

	badTargets := filepath.Join(t.TempDir(), "targets.json")
	require.NoError(t, os.WriteFile(badTargets, []byte("{not json"), 0o644))

	tests := []struct {
		name    string
		args    []string
		stdin   string
		wantErr string
	}{
		{"outline without a filepath", []string{"outline", "-f", ""}, "", "filepath cannot be empty"},
		{"outline of a deleted file", []string{"outline", "-f", "gone.go"}, "", "not found"},
		{"edit --edits-file pointing nowhere", []string{"edit", "-f", "main.go", "--edits-file", "/nonexistent/edits.json"}, "", "failed to read --edits-file"},
		{"edit --edits with malformed JSON", []string{"edit", "-f", "main.go", "--edits", "not-json"}, "", "invalid --edits JSON"},
		{"edit --edits with an empty array", []string{"edit", "-f", "main.go", "--edits", "[]"}, "", "cannot be empty"},
		{"edit --edits from stdin with an unknown field", []string{"edit", "-f", "main.go", "--edits", "-"}, `[{"old":"a","new":"b","bogus":1}]`, "invalid --edits JSON"},
		{"edit --edits combined with --old", []string{"edit", "-f", "main.go", "--edits", "[]", "--old", "x"}, "", "cannot combine"},
		{"batch-read with a missing targets file", []string{"batch-read", "--targets-file", "/nonexistent/t.json"}, "", "failed to read targets file"},
		{"batch-read with malformed targets file", []string{"batch-read", "--targets-file", badTargets}, "", "invalid targets JSON"},
		{"batch-read with malformed stdin", []string{"batch-read"}, "[1,", "invalid targets JSON"},
		{"files with unknown kind", []string{"files", "--kind", "banana"}, "", ""},
		{"search with unknown kind", []string{"search", "-k", "x", "--kind", "banana"}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(append([]string{"--root", root}, tt.args...), tt.stdin)

			assert.NotEqual(t, 0, code)
			assert.Empty(t, stdout, "errors go to stderr only")
			assert.Contains(t, stderr, tt.wantErr)
		})
	}
}

func TestCLI_EditAcceptsEditsFromFile(t *testing.T) {
	root := setupFixtureRoot(t)
	code, _, stderr := runCLI([]string{"--root", root, "index"}, "")
	require.Equal(t, 0, code, stderr)

	editsFile := filepath.Join(t.TempDir(), "edits.json")
	require.NoError(t, os.WriteFile(editsFile, []byte(`[{"old":"package main","new":"package main // edited"}]`), 0o644))

	code, stdout, stderr := runCLI([]string{"--root", root, "edit", "-f", "main.go", "--edits-file", editsFile}, "")

	require.Equal(t, 0, code, stderr)
	assert.NotEmpty(t, stdout)
	after, err := os.ReadFile(filepath.Join(root, "main.go"))
	require.NoError(t, err)
	assert.Contains(t, string(after), "package main // edited")
}
