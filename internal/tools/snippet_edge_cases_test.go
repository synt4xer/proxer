package tools

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/synt4xer/proxer/internal/domain"
)

func TestSnippet_DegenerateQueriesStillReturnBoundedOutput(t *testing.T) {
	t.Run("empty chunk content yields an empty snippet", func(t *testing.T) {
		_, snippet := locateHitAndBuildSnippet("", 10, []string{"x"}, "content")
		assert.Empty(t, snippet)
	})
	t.Run("only blank terms means there is nothing to locate", func(t *testing.T) {
		line, offset := findFirstHit("alpha\nbeta", 1, []string{"", ""})
		assert.Zero(t, line)
		assert.Zero(t, offset)
	})
	t.Run("term absent from the chunk reports no hit", func(t *testing.T) {
		line, offset := findFirstHit("alpha\nbeta", 1, []string{"zzz"})
		assert.Zero(t, line)
		assert.Zero(t, offset)
	})
	t.Run("hit on the final line without a trailing newline", func(t *testing.T) {
		line, _ := findFirstHit("alpha\nbeta needle", 7, []string{"needle"})
		assert.Equal(t, 8, line)
	})
	t.Run("blank terms leave text un-highlighted", func(t *testing.T) {
		assert.Equal(t, "plain text", highlightTerms("plain text", []string{"", ""}))
	})
	t.Run("long chunk is trimmed around the hit", func(t *testing.T) {
		content := strings.Repeat("filler ", 400) + "needle " + strings.Repeat("tail ", 400)
		_, snippet := locateHitAndBuildSnippet(content, 1, []string{"needle"}, "content")
		assert.Contains(t, snippet, "needle")
		assert.Less(t, len(snippet), len(content))
	})
}

func TestSymbolScoring_NoUsableTermsLeavesCandidatesUntouched(t *testing.T) {
	c := pathClassifier{}
	candidates := []domain.SearchResultDB{{Filepath: "a.go", Content: "func A() {}", Score: 1}}

	c.applySymbolScoring(nil, "A", []string{"A"})
	c.applySymbolScoring(candidates, "A", nil)
	c.applySymbolScoring(candidates, "", []string{"", ""})

	assert.Equal(t, 1.0, candidates[0].Score)
}

func TestMatchPathPrefix_EmptyPrefixMatchesEverything(t *testing.T) {
	assert.True(t, matchPathPrefix("any/file.go", ""))
	assert.True(t, matchPathPrefix("svc/api/x.go", "svc/api"))
	assert.False(t, matchPathPrefix("svc/apix/x.go", "svc/api"))
}

func TestKindMultiplier_UnknownKindIsNeutral(t *testing.T) {
	assert.Equal(t, 1.0, kindMultiplier(fileKind(99)))
	assert.Less(t, kindMultiplier(kindAssets), 1.0)
}
