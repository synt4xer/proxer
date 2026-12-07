package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
)

func TestExactSearch_FindsErrorStringsAndRegexesWithoutIndex(t *testing.T) {
	root, db := setupEditWorkspace(t, map[string]string{
		"svc/handler.go": "package svc\n\nfunc Handle() error {\n\treturn errors.New(\"Connection REFUSED (code=503)\")\n}\n",
		"svc/other.go":   "package svc\n\nfunc Other() {}\n",
	})

	tests := []struct {
		name       string
		keyword    string
		mode       string
		ignoreCase bool
		wantFiles  []string
		wantErr    string
	}{
		{"literal punctuation-heavy log message", `(code=503)`, "literal", false, []string{"svc/handler.go"}, ""},
		{"literal match is case sensitive by default", `connection refused`, "literal", false, nil, ""},
		{"literal match honours ignore-case", `connection refused`, "literal", true, []string{"svc/handler.go"}, ""},
		{"regex for HTTP status code", `code=5\d\d`, "regex", false, []string{"svc/handler.go"}, ""},
		{"regex ignore-case", `connection\s+refused`, "regex", true, []string{"svc/handler.go"}, ""},
		{"regex that does not compile", `(unclosed`, "regex", false, nil, "invalid regex"},
		{"empty keyword yields nothing", ``, "literal", false, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := PerformSearch(db, root, tt.keyword, SearchOptions{
				Mode: tt.mode, IgnoreCase: tt.ignoreCase, NoRefresh: true,
			})
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			var got []string
			for _, r := range resp.Results {
				got = append(got, r.Filepath)
			}
			assert.Equal(t, tt.wantFiles, got)
		})
	}
}

func TestExactSearch_CancelledRequestStopsTheWalk(t *testing.T) {
	root, db := setupEditWorkspace(t, map[string]string{"a.go": "package a\n"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := PerformSearch(db, root, "package", SearchOptions{Ctx: ctx, Mode: "literal", NoRefresh: true})

	require.ErrorIs(t, err, context.Canceled)
}

func TestExactSearch_OversizedFilesAreNotScanned(t *testing.T) {
	root, db := setupEditWorkspace(t, map[string]string{"small.go": "package s // needle\n"})
	big := strings.Repeat("needle filler line\n", config.MaxFileSize/10)
	require.NoError(t, os.WriteFile(filepath.Join(root, "big.go"), []byte(big), 0o644))

	resp, err := PerformSearch(db, root, "needle", SearchOptions{Mode: "literal", NoRefresh: true, Limit: 50})
	require.NoError(t, err)

	require.Len(t, resp.Results, 1)
	assert.Equal(t, "small.go", resp.Results[0].Filepath)
}

func TestExactSearch_RepeatedHitsInOneFileYieldDistinctChunks(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 200; i++ {
		if i%5 == 0 {
			b.WriteString("hit marker\n")
		} else {
			fmt.Fprintf(&b, "filler %d\n", i)
		}
	}
	root, db := setupEditWorkspace(t, map[string]string{"log.txt": b.String()})

	resp, err := PerformSearch(db, root, "hit marker", SearchOptions{Mode: "literal", NoRefresh: true, MaxPerFile: 5, Limit: 50})
	require.NoError(t, err)

	seen := map[string]bool{}
	for _, r := range resp.Results {
		key := r.Chunk
		assert.False(t, seen[key], "duplicate chunk %s", key)
		seen[key] = true
	}
	assert.NotEmpty(t, resp.Results)
}

func TestBuildUnifiedDiff_ReportsRealisticEdits(t *testing.T) {
	t.Run("identical content has no diff", func(t *testing.T) {
		d, truncated := buildUnifiedDiff("a.go", "x\ny", "x\ny")
		assert.False(t, truncated)
		assert.Empty(t, d)
	})
	t.Run("single changed line shows context and markers", func(t *testing.T) {
		d, truncated := buildUnifiedDiff("a.go", "a\nb\nc\nd\ne", "a\nb\nX\nd\ne")
		assert.False(t, truncated)
		assert.Contains(t, d, "-c")
		assert.Contains(t, d, "+X")
	})
	t.Run("pure insertion and pure deletion", func(t *testing.T) {
		d, truncated := buildUnifiedDiff("a.go", "a\nb", "a\nnew\nb")
		assert.False(t, truncated)
		assert.Contains(t, d, "+new")
		d, truncated = buildUnifiedDiff("a.go", "a\nold\nb", "a\nb")
		assert.False(t, truncated)
		assert.Contains(t, d, "-old")
	})
	t.Run("distant changes produce separate hunks", func(t *testing.T) {
		var before, after []string
		for i := 0; i < 40; i++ {
			before = append(before, fmt.Sprintf("line %d", i))
			after = append(after, fmt.Sprintf("line %d", i))
		}
		after[2] = "changed early"
		after[35] = "changed late"
		d, truncated := buildUnifiedDiff("a.go", strings.Join(before, "\n"), strings.Join(after, "\n"))
		assert.False(t, truncated)
		assert.GreaterOrEqual(t, strings.Count(d, "@@"), 4, "two hunks have two @@ markers each")
	})
	t.Run("huge rewrite is capped on a line boundary", func(t *testing.T) {
		var before, after []string
		for i := 0; i < 1500; i++ {
			before = append(before, fmt.Sprintf("old %d", i))
			after = append(after, fmt.Sprintf("new %d", i))
		}
		d, truncated := buildUnifiedDiff("big.go", strings.Join(before, "\n"), strings.Join(after, "\n"))
		assert.True(t, truncated)
		assert.LessOrEqual(t, len(d), config.MaxEditDiffBytes)
	})
	t.Run("single enormous line is dropped and flagged truncated", func(t *testing.T) {
		d, truncated := buildUnifiedDiff("min.js", "a", strings.Repeat("z", config.MaxEditDiffBytes*2))
		assert.True(t, truncated)
		assert.NotContains(t, d, "z")
	})
}

func TestComputeMidDiff_PreservesLeadingEqualLines(t *testing.T) {
	ops := computeMidDiff([]string{"same", "old"}, []string{"same", "new"}, 0, 0)
	require.NotEmpty(t, ops)
	assert.Equal(t, opEqual, ops[0].kind)
	assert.Equal(t, "same", ops[0].line)
}

func TestPerformEdit_AnchorMismatchWithOverlappingNearMatches(t *testing.T) {
	content := "func step() {\n\tlog(\"a\")\n\tlog(\"b\")\n\tlog(\"a\")\n\tlog(\"b\")\n\tlog(\"a\")\n}\n"
	root, db := setupEditWorkspace(t, map[string]string{"repeat.go": content})

	_, err := PerformEditWithOptions(t.Context(), db, root, "repeat.go", 0, 0, "", "", EditOptions{
		OldContent: "\tlog(\"a\")\n\tlog(\"b\")\n\tlog(\"c\")",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "candidates:")
}
