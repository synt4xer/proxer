package outline

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJSONExtractor_TruncatedOrMalformedConfigIsFlaggedPartial(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{"object ends right after opening brace", `{`},
		{"object key is not a string", `{ 1: 2 }`},
		{"object key string is unterminated", `{"name`},
		{"object key missing colon", `{"name" 1}`},
		{"object value missing after colon", `{"name":`},
		{"object ends after value without delimiter", `{"a": 1`},
		{"object has junk between members", `{"a": 1 "b": 2}`},
		{"object has trailing comma then EOF", `{"a": 1,`},
		{"array ends after opening bracket", `[`},
		{"array element is invalid", `[1, @]`},
		{"array ends after element", `[1`},
		{"array has junk between elements", `[1 2]`},
		{"array has trailing comma then EOF", `[1,`},
		{"string ends with dangling escape", `{"a": "x\`},
		{"string contains raw control character", "{\"a\": \"line\nbreak\"}"},
		{"literal true is misspelled", `{"ok": tru}`},
		{"number is a bare minus sign", `{"n": -}`},
		{"number has dot without fraction", `{"n": 1.}`},
		{"number has exponent without digits", `{"n": 1e}`},
		{"number has signed exponent without digits", `{"n": 1e+}`},
		{"trailing garbage after valid document", `{"a": 1} extra`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := Extract("config.json", []byte(tt.src))
			require.NoError(t, err)
			assert.Equal(t, "json", res.Language)
			assert.True(t, res.PartialParse, "malformed input must be flagged partial")
		})
	}
}

func TestJSONExtractor_ValidDocumentsAreNotPartial(t *testing.T) {
	src := `{
  "empty_obj": {},
  "empty_arr": [],
  "flags": [true, false, null],
  "price": -12.5e+3,
  "path": "C:\\tmp \u00e9",
  "items": [{"id": 1}, {"id": 2}],
  "bad\escape": "ünï"
}`
	res, err := Extract("data.json", []byte(src))
	require.NoError(t, err)
	assert.False(t, res.PartialParse)

	names := make(map[string]Symbol)
	for _, s := range res.Symbols {
		names[s.QualifiedName] = s
	}
	assert.Contains(t, names, "empty_obj")
	assert.Contains(t, names, "items.id")
	assert.Contains(t, names, "price")
}

func TestJSONExtractor_ScalarAndWhitespaceOnlyDocuments(t *testing.T) {
	for _, src := range []string{"", "   \n\t ", `"just a string"`, `42`, `null`} {
		res, err := Extract("v.json", []byte(src))
		require.NoError(t, err)
		assert.Empty(t, res.Symbols)
		assert.False(t, res.PartialParse, "src=%q", src)
	}
}

func TestMarkdownExtractor_HeadingEdgeCases(t *testing.T) {
	tests := []struct {
		name      string
		src       string
		wantNames []string
	}{
		{"only a trailing newline yields no headings", "\n", nil},
		{"hash without space is plain text", "#nospace\n", nil},
		{"seven hashes is not a heading", "####### too deep\n", nil},
		{"four-space indent is a code block", "    # code\n", nil},
		{"empty ATX heading is ignored", "#\n## \n", nil},
		{"closing hashes are stripped", "## Title ##\n", []string{"Title"}},
		{"hashes glued to text are kept", "## C#\n", []string{"C#"}},
		{"setext h1 and h2", "Intro\n=====\n\nDetails\n-----\n", []string{"Intro", "Details"}},
		{"line with mixed underline chars is not setext", "Title\n=-=\n", nil},
		{"tilde fence hides headings", "~~~\n# hidden\n~~~\n# shown\n", []string{"shown"}},
		{"shorter closing fence keeps block open", "````\n# hidden\n```\n# still hidden\n````\n# shown\n", []string{"shown"}},
		{"backtick fence with backtick in info is not a fence", "``` a`b\n# visible\n", []string{"visible"}},
		{"fence marker with only two chars is not a fence", "``\n# visible\n", []string{"visible"}},
		{"CRLF line endings", "# One\r\n\r\n## Two\r\n", []string{"One", "Two"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := Extract("doc.md", []byte(tt.src))
			require.NoError(t, err)
			var got []string
			for _, s := range res.Symbols {
				got = append(got, s.Name)
			}
			assert.Equal(t, tt.wantNames, got)
		})
	}
}

func TestMarkdownExtractor_NestedSectionsGetHierarchicalNamesAndRanges(t *testing.T) {
	src := "# Guide\n## Install\n### Linux\n## Usage\n# Appendix\n"
	res, err := Extract("guide.md", []byte(src))
	require.NoError(t, err)
	require.Len(t, res.Symbols, 5)

	assert.Equal(t, "Guide > Install > Linux", res.Symbols[2].QualifiedName)
	assert.Equal(t, "Guide > Usage", res.Symbols[3].QualifiedName)
	assert.Equal(t, 4, res.Symbols[0].EndLine, "h1 spans until the next h1")
	assert.Equal(t, 3, res.Symbols[1].EndLine, "h2 spans until the next h2")
	assert.Equal(t, 5, res.Symbols[4].EndLine)
}
