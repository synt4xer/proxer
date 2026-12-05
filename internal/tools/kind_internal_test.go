package tools

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/filesystem"
)

func TestClassifyPath(t *testing.T) {
	tests := []struct {
		path     string
		expected fileKind
	}{
		{path: "internal/tools/search.go", expected: kindCode},
		{path: "internal/tools/tools_test.go", expected: kindTest},
		{path: "web/auth.test.ts", expected: kindTest},
		{path: "web/auth.spec.tsx", expected: kindTest},
		{path: "web/__tests__/helpers.ts", expected: kindTest},
		{path: "tests/test_auth.py", expected: kindTest},
		{path: "tests/auth_test.py", expected: kindTest},
		{path: "spec/auth_spec.rb", expected: kindTest},
		{path: "src/test/java/AuthServiceTest.java", expected: kindTest},
		{path: "AuthServiceIT.java", expected: kindTest},
		{path: "AuthServiceTests.cs", expected: kindTest},
		{path: "auth_test.cpp", expected: kindTest},
		{path: "test_auth.c", expected: kindTest},
		{path: "AuthTest.php", expected: kindTest},
		{path: "AuthTests.swift", expected: kindTest},
		{path: "auth_test.exs", expected: kindTest},
		{path: "auth_test.dart", expected: kindTest},
		{path: "AuthSpec.scala", expected: kindTest},
		{path: "tests/integration.rs", expected: kindTest},
		// Non-test Java file ending in it.java must stay kindCode.
		{path: "src/main/java/Audit.java", expected: kindCode},
		{path: "PLAN.md", expected: kindDocs},
		{path: "docs/notes.mdx", expected: kindDocs},
		{path: "NOTES.TXT", expected: kindDocs},
		{path: "manual.rst", expected: kindDocs},
		// Docs and assets win over test substrings in the filename.
		{path: "docs/auth.test.md", expected: kindDocs},
		{path: "dist/auth.test.js.map", expected: kindAssets},
		{path: "static/htmx.min.js", expected: kindAssets},
		{path: "web/app.Min.CSS", expected: kindAssets},
		{path: "dist/app.js.map", expected: kindAssets},
		{path: "package-lock.json", expected: kindAssets},
		{path: "go.sum", expected: kindAssets},
		{path: "web/pnpm-lock.yaml", expected: kindAssets},
		// A lockfile name only counts as a file name, not as a suffix.
		{path: "notes/go.sum.md", expected: kindDocs},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			assert.Equal(t, tt.expected, classifyPath(tt.path))
		})
	}
}

func TestParseKind(t *testing.T) {
	for value, expected := range map[string]fileKind{
		"":       kindAll,
		"all":    kindAll,
		"ALL":    kindAll,
		"code":   kindCode,
		"test":   kindTest,
		" docs ": kindDocs,
	} {
		kind, err := parseKind(value)
		require.NoError(t, err, "value %q", value)
		assert.Equal(t, expected, kind, "value %q", value)
	}

	_, err := parseKind("tests")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid kind")
}

func TestOrderByKind(t *testing.T) {
	// Ranked as they come out of the query: a doc first, then an asset, then
	// a test file, then two production code files.
	candidates := []domain.SearchResultDB{
		{Filepath: "PLAN.md"},
		{Filepath: "static/htmx.min.js"},
		{Filepath: "internal/tools/tools_test.go"},
		{Filepath: "internal/tools/search.go"},
		{Filepath: "internal/tools/kind.go"},
	}

	ordered := orderByKind(candidates, kindAll)
	require.Len(t, ordered, 5)
	assert.Equal(t, []string{
		"internal/tools/search.go",
		"internal/tools/kind.go",
		"internal/tools/tools_test.go",
		"PLAN.md",
		"static/htmx.min.js",
	}, paths(ordered), "production code must lead, then tests, then docs, then assets")

	docs := orderByKind(candidates, kindDocs)
	require.Len(t, docs, 1)
	assert.Equal(t, "PLAN.md", docs[0].Filepath)

	code := orderByKind(candidates, kindCode)
	require.Len(t, code, 3)
	assert.Equal(t, []string{
		"internal/tools/search.go",
		"internal/tools/kind.go",
		"internal/tools/tools_test.go",
	}, paths(code), "--kind code keeps both production code and tests, production first")
}

func TestOrderByKindSoftMultipliers(t *testing.T) {
	// Strong exact matches in tests or docs can outrank weak 1-token code noise,
	// while equal scores still preserve Code > Test > Docs > Assets.
	candidates := []domain.SearchResultDB{
		{Filepath: "weak_code.go", Score: -1.5},
		{Filepath: "strong_test_test.go", Score: -10.0}, // -10.0 * 0.6 = -6.0
		{Filepath: "strong_doc.md", Score: -10.0},       // -10.0 * 0.35 = -3.5
		{Filepath: "equal_doc.md", Score: -2.0},         // -2.0 * 0.35 = -0.7
		{Filepath: "equal_code.go", Score: -2.0},        // -2.0 * 1.0 = -2.0
		{Filepath: "static/app.min.js", Score: -5.0},    // -5.0 * 0.1 = -0.5
	}

	ordered := orderByKind(candidates, kindAll)
	assert.Equal(t, []string{
		"strong_test_test.go",
		"strong_doc.md",
		"equal_code.go",
		"weak_code.go",
		"equal_doc.md",
		"static/app.min.js",
	}, paths(ordered))
}

func paths(results []domain.SearchResultDB) []string {
	out := make([]string, 0, len(results))
	for _, result := range results {
		out = append(out, result.Filepath)
	}
	return out
}

func TestDocsExtensionsRoundTrip(t *testing.T) {
	docCount := 0
	for ext, kind := range config.AllowedExtensions {
		if kind != config.KindDocs {
			continue
		}
		docCount++
		sample := "docs/sample" + ext
		ok, reason := filesystem.IsIndexableFileName("sample"+ext, false)
		assert.True(t, ok, "doc extension %s must be indexable", ext)
		assert.Equal(t, filesystem.SkipNone, reason)
		assert.Equal(t, kindDocs, classifyPath(sample), "doc extension %s must classify as kindDocs", ext)
		assert.Contains(t, docsPathMatch, "filepath:"+strings.TrimPrefix(ext, "."), "docsPathMatch must include %s", ext)
	}
	assert.Equal(t, 7, docCount, "expected .md, .mdx, .txt, .rst, .adoc, .org, .tex in KindDocs")
}

func TestPathClassifierCustomRules(t *testing.T) {
	classifier := pathClassifier{
		customExts: map[string]config.FileKind{
			".notes": config.KindDocs,
			".md":    config.KindCode,
			".dsl":   config.KindCode,
		},
		customNames: map[string]config.FileKind{
			"OWNERS":   config.KindDocs,
			"Justfile": config.KindCode,
		},
	}

	assert.Equal(t, kindDocs, classifier.classify("docs/OWNERS"))
	assert.Equal(t, kindCode, classifier.classify("Justfile"))
	assert.Equal(t, kindDocs, classifier.classify("notes/todo.notes"))
	assert.Equal(t, kindCode, classifier.classify("README.md"))
	assert.Equal(t, kindCode, classifier.classify("rules/app.dsl"))
	assert.Equal(t, kindTest, classifier.classify("rules/app.test.dsl"))

	customNameTestClassifier := pathClassifier{
		customNames: map[string]config.FileKind{
			"app.test.custom": config.KindCode,
		},
	}
	assert.Equal(t, kindTest, customNameTestClassifier.classify("pkg/app.test.custom"))

	expr := classifier.docsMatchExpr()
	assert.Contains(t, expr, "filepath:notes")
	assert.Contains(t, expr, "filepath:OWNERS")
	assert.Contains(t, expr, "filepath:txt")
	assert.NotContains(t, expr, "filepath:md)")
	assert.NotContains(t, expr, "filepath:md ")
	assert.Contains(t, classifier.restrictToDocs("foo"), " AND ")
	assert.Contains(t, classifier.excludeDocs("foo"), " NOT ")

	parts := classifier.partitionByKind([]domain.SearchResultDB{
		{Filepath: "docs/OWNERS"},
		{Filepath: "rules/app.dsl"},
		{Filepath: "rules/app.test.dsl"},
		{Filepath: "go.sum"},
	})
	assert.Len(t, parts[kindDocs], 1)
	assert.Len(t, parts[kindCode], 1)
	assert.Len(t, parts[kindTest], 1)
	assert.Len(t, parts[kindAssets], 1)
}

func TestApplySymbolScoringSymbolDefAndLiteralBoost(t *testing.T) {
	c := pathClassifier{}

	t.Run("production declared symbol outranks test and parameter-only def", func(t *testing.T) {
		candidates := []domain.SearchResultDB{
			{
				Filepath: "crates/ledger/tests/settlement_test.rs",
				Content:  "use ledger::SettlementBatcher;\nfn test_settlement_batcher() {\n\tlet mut batcher = SettlementBatcher::new(1);\n}",
				Score:    -2.2,
			},
			{
				Filepath: "crates/ledger/src/caller.rs",
				Content:  "pub fn run(batcher: &SettlementBatcher) {}",
				Score:    -1.2,
			},
			{
				Filepath: "crates/ledger/src/settlement.rs",
				Content:  "pub struct SettlementBatcher {\n\tpub limit: usize,\n}",
				Score:    -1.0,
			},
		}

		c.applySymbolScoring(candidates, "Batcher", []string{"Batcher"})
		ordered := c.orderByKind(candidates, kindAll)
		require.Len(t, ordered, 3)
		assert.Equal(t, "crates/ledger/src/settlement.rs", ordered[0].Filepath)
		assert.Equal(t, "crates/ledger/src/caller.rs", ordered[1].Filepath)
		assert.Equal(t, "crates/ledger/tests/settlement_test.rs", ordered[2].Filepath)
	})

	t.Run("exact literal include query boosts exact line without import demotion", func(t *testing.T) {
		candidates := []domain.SearchResultDB{
			{
				Filepath: "native/src/ring_buffer.hpp",
				Content:  "#include <vector>\nclass RingBuffer {\n\tint buffer_;\n};",
				Score:    -3.0,
			},
			{
				Filepath: "native/src/ring_buffer.cpp",
				Content:  "#include \"ring_buffer.hpp\"\nbool RingBuffer::pushFrame(int s) { return true; }",
				Score:    -2.2,
			},
		}

		c.applySymbolScoring(candidates, `#include "ring_buffer.hpp"`, []string{"include", "ring", "buffer", "hpp"})
		require.Len(t, candidates, 2)
		assert.Equal(t, "native/src/ring_buffer.cpp", candidates[0].Filepath)
	})

	t.Run("non-import query still demotes import-only matches", func(t *testing.T) {
		candidates := []domain.SearchResultDB{
			{
				Filepath: "a/importer.go",
				Content:  "import \"example.com/VerifyAccessToken\"",
				Score:    -2.0,
			},
			{
				Filepath: "b/caller.go",
				Content:  "res := VerifyAccessToken(raw)",
				Score:    -1.8,
			},
		}

		c.applySymbolScoring(candidates, "VerifyAccessToken", []string{"VerifyAccessToken"})
		require.Len(t, candidates, 2)
		assert.Equal(t, "b/caller.go", candidates[0].Filepath)
	})
}
