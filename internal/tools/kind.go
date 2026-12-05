package tools

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
)

// fileKind is the ranking class of a path. A query for a common token matches
// documentation and minified assets as readily as code, and the agent almost
// always wants the code first, so the kind decides the order rather than the
// SQL: demoting in SQL measured 20 ms to 78 ms more than the whole unfiltered
// query.
type fileKind int

const (
	kindCode fileKind = iota
	kindTest
	kindDocs
	kindAssets
)

// kindAll keeps every kind in the demotion order: production code, then tests,
// then docs, then assets. It is a filter value rather than a fileKind because
// no file is "all kinds".
const kindAll = fileKind(-1)

// assetLockfiles are dependency locks: generated, large, and never what a code
// question is asking for.
var assetLockfiles = map[string]struct{}{
	"package-lock.json": {},
	"pnpm-lock.yaml":    {},
	"yarn.lock":         {},
	"bun.lockb":         {},
	"go.sum":            {},
	"cargo.lock":        {},
	"composer.lock":     {},
	"gemfile.lock":      {},
	"poetry.lock":       {},
	"uv.lock":           {},
	"podfile.lock":      {},
	"flake.lock":        {},
}

// classifyPath sorts a result path into the demotion order. It reads the path
// only, because the body is not available at query time and the path rules
// already cover the file the field report hit (static/htmx.min.js) as well as
// test files that would otherwise outrank the symbol they test.
type pathClassifier struct {
	customExts  map[string]config.FileKind
	customNames map[string]config.FileKind
}

func (c pathClassifier) classify(filePath string) fileKind {
	return classifyPathWithRules(filePath, c.customExts, c.customNames)
}

func classifyPath(filePath string) fileKind {
	return classifyPathWithRules(filePath, nil, nil)
}

func classifyPathWithRules(filePath string, customExts, customNames map[string]config.FileKind) fileKind {
	rawBase := filepath.Base(filePath)
	base := strings.ToLower(rawBase)

	if strings.Contains(base, ".min.") || filepath.Ext(base) == ".map" {
		return kindAssets
	}
	if _, ok := assetLockfiles[base]; ok {
		return kindAssets
	}
	if kind, ok := customNames[rawBase]; ok {
		if kind == config.KindDocs {
			return kindDocs
		}
		if isTestPath(filePath, base) {
			return kindTest
		}
		return kindCode
	}
	if kind, ok := config.AllowedExactNames[rawBase]; ok && kind == config.KindDocs {
		return kindDocs
	}
	ext := strings.ToLower(filepath.Ext(base))
	if kind, ok := customExts[ext]; ok {
		if kind == config.KindDocs {
			return kindDocs
		}
		if isTestPath(filePath, base) {
			return kindTest
		}
		return kindCode
	}
	if kind, ok := config.AllowedExtensions[ext]; ok && kind == config.KindDocs {
		return kindDocs
	}
	if isTestPath(filePath, base) {
		return kindTest
	}
	return kindCode
}

// isTestPath reports whether a non-asset, non-doc file is a test file so that
// production definitions lead before test call sites.
func isTestPath(filePath, lowerBase string) bool {
	rawBase := filepath.Base(filePath)
	switch {
	case strings.HasSuffix(lowerBase, "_test.go"),
		strings.HasSuffix(lowerBase, "_test.py"),
		strings.HasSuffix(lowerBase, "_test.rs"),
		strings.HasSuffix(lowerBase, "_test.c"),
		strings.HasSuffix(lowerBase, "_test.cc"),
		strings.HasSuffix(lowerBase, "_test.cpp"),
		strings.HasSuffix(lowerBase, "_test.exs"),
		strings.HasSuffix(lowerBase, "_test.dart"),
		strings.HasSuffix(lowerBase, "_spec.rb"),
		strings.HasSuffix(lowerBase, "test.java"),
		strings.HasSuffix(lowerBase, "tests.java"),
		strings.HasSuffix(rawBase, "IT.java"),
		strings.HasSuffix(lowerBase, "test.kt"),
		strings.HasSuffix(lowerBase, "tests.kt"),
		strings.HasSuffix(lowerBase, "test.cs"),
		strings.HasSuffix(lowerBase, "tests.cs"),
		strings.HasSuffix(lowerBase, "test.php"),
		strings.HasSuffix(lowerBase, "test.swift"),
		strings.HasSuffix(lowerBase, "tests.swift"),
		strings.HasSuffix(lowerBase, "spec.scala"),
		strings.HasSuffix(lowerBase, "suite.scala"),
		strings.HasPrefix(lowerBase, "test_") && (strings.HasSuffix(lowerBase, ".py") ||
			strings.HasSuffix(lowerBase, ".c") ||
			strings.HasSuffix(lowerBase, ".cc") ||
			strings.HasSuffix(lowerBase, ".cpp")):
		return true
	}
	if strings.Contains(lowerBase, ".test.") || strings.Contains(lowerBase, ".spec.") {
		return true
	}
	slashPath := "/" + filepath.ToSlash(strings.ToLower(filePath))
	return strings.Contains(slashPath, "/__tests__/") ||
		strings.Contains(slashPath, "/src/test/") ||
		strings.Contains(slashPath, "/test/") ||
		strings.Contains(slashPath, "/tests/") ||
		strings.Contains(slashPath, "/spec/")
}

// parseKind turns a caller's --kind value into a filter. An empty value is the
// default, not an error, so both interfaces can leave the flag out.
func parseKind(value string) (fileKind, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "all":
		return kindAll, nil
	case "code":
		return kindCode, nil
	case "test":
		return kindTest, nil
	case "docs":
		return kindDocs, nil
	default:
		return kindAll, fmt.Errorf("invalid kind %q: expected code, test, docs, or all", value)
	}
}

// docsPathMatch constrains an FTS5 expression to the paths of documentation.
// Derived from config.AllowedExtensions so the pre-filter and registry cannot
// drift. The filter is a coarse pre-filter for the query; exact classification
// still happens in Go, where a path with a doc token in a directory name is
// caught.
var docsPathMatch = buildDocsPathMatch()

func buildDocsPathMatch() string {
	exts := make([]string, 0, 4)
	for ext, kind := range config.AllowedExtensions {
		if kind == config.KindDocs {
			exts = append(exts, strings.TrimPrefix(ext, "."))
		}
	}
	sort.Strings(exts)
	clauses := make([]string, len(exts))
	for i, ext := range exts {
		clauses[i] = "filepath:" + ext
	}
	return "(" + strings.Join(clauses, " OR ") + ")"
}

func (c pathClassifier) docsMatchExpr() string {
	if len(c.customExts) == 0 && len(c.customNames) == 0 {
		return docsPathMatch
	}
	docTokens := make(map[string]struct{}, 8)
	for ext, kind := range config.AllowedExtensions {
		if kind == config.KindDocs {
			if override, ok := c.customExts[ext]; ok && override != config.KindDocs {
				continue
			}
			docTokens[strings.TrimPrefix(ext, ".")] = struct{}{}
		}
	}
	for ext, kind := range c.customExts {
		if kind == config.KindDocs {
			docTokens[strings.TrimPrefix(ext, ".")] = struct{}{}
		}
	}
	for name, kind := range c.customNames {
		if kind == config.KindDocs {
			docTokens[name] = struct{}{}
		}
	}
	tokens := make([]string, 0, len(docTokens))
	for tok := range docTokens {
		tokens = append(tokens, tok)
	}
	sort.Strings(tokens)
	clauses := make([]string, len(tokens))
	for i, tok := range tokens {
		clauses[i] = "filepath:" + tok
	}
	return "(" + strings.Join(clauses, " OR ") + ")"
}

func (c pathClassifier) restrictToDocs(matchQuery string) string {
	return "(" + matchQuery + ") AND " + c.docsMatchExpr()
}

func (c pathClassifier) excludeDocs(matchQuery string) string {
	return "(" + matchQuery + ") NOT " + c.docsMatchExpr()
}

func (c pathClassifier) partitionByKind(candidates []domain.SearchResultDB) [4][]domain.SearchResultDB {
	var groups [4][]domain.SearchResultDB
	for _, candidate := range candidates {
		k := c.classify(candidate.Filepath)
		groups[k] = append(groups[k], candidate)
	}
	return groups
}

func kindMultiplier(kind fileKind) float64 {
	switch kind {
	case kindCode:
		return 1.0
	case kindTest:
		return 0.6
	case kindDocs:
		return 0.35
	case kindAssets:
		return 0.1
	default:
		return 1.0
	}
}

func (c pathClassifier) sortBySoftKindScore(candidates []domain.SearchResultDB) []domain.SearchResultDB {
	ordered := make([]domain.SearchResultDB, len(candidates))
	copy(ordered, candidates)
	sort.SliceStable(ordered, func(i, j int) bool {
		ki := c.classify(ordered[i].Filepath)
		kj := c.classify(ordered[j].Filepath)
		si := ordered[i].Score * kindMultiplier(ki)
		sj := ordered[j].Score * kindMultiplier(kj)
		if si != sj {
			return si < sj
		}
		return ki < kj
	})
	return ordered
}

// filterKind drops every candidate that is not of kind. When kind is kindCode,
// both production code and test files are kept and ranked with soft kind
// multipliers so an explicit --kind code still finds tests while preferring
// production definitions on equal matches.
func (c pathClassifier) filterKind(candidates []domain.SearchResultDB, kind fileKind) []domain.SearchResultDB {
	if kind == kindCode {
		kept := make([]domain.SearchResultDB, 0, len(candidates))
		for _, candidate := range candidates {
			k := c.classify(candidate.Filepath)
			if k == kindCode || k == kindTest {
				kept = append(kept, candidate)
			}
		}
		return c.sortBySoftKindScore(kept)
	}
	kept := make([]domain.SearchResultDB, 0, len(candidates))
	for _, candidate := range candidates {
		if c.classify(candidate.Filepath) == kind {
			kept = append(kept, candidate)
		}
	}
	return kept
}

var (
	importBlockStartRe = regexp.MustCompile(`^\s*(?:import|use\s+.*|from\s+\S+\s+import)\s*[({]\s*$`)
	importLineRe       = regexp.MustCompile(`^\s*(?:import\b|from\s+\S+\s+import\b|export\s+.*\s+from\b|require(?:_relative|_once)?[\s(]|#?(?:include|import)(?:_once)?[\s<"(]|use\s+|using\s+|alias\s+|extern\s+crate\b|source\s+)`)
	defLineRe          = regexp.MustCompile(`^\s*(?:(?:pub(?:\([^)]*\))?|public|private|protected|internal|static|abstract|override|final|sealed|virtual|inline|constexpr|extern|export|default|async|suspend|unsafe|const|readonly)\s+)*(?:func|function|fn|def|defp|defmacro|defmodule|fun|sub|proc|class|struct|interface|trait|protocol|enum|union|record|type|typedef|object|module|namespace|data|newtype|impl|val|let|var|const)\b`)
	sqlDefLineRe       = regexp.MustCompile(`(?i)^\s*create\s+(?:or\s+replace\s+)?(?:unique\s+)?(?:table|view|index|function|procedure)\b`)
	hclDefLineRe       = regexp.MustCompile(`^\s*(?:resource|data|module)\s+"`)
	goMethodSymRe      = regexp.MustCompile(`^\s*func\s*\([^)]*\)\s*([A-Za-z_][A-Za-z0-9_]*)`)
	defSymIdentRe      = regexp.MustCompile(`^(?:func|function|fn|def|defp|defmacro|defmodule|fun|sub|proc|class|struct|interface|trait|protocol|enum|union|record|type|typedef|object|module|namespace|data|newtype|impl|val|let|var|const)\s+([A-Za-z_][A-Za-z0-9_.]*)`)
	sqlSymIdentRe      = regexp.MustCompile(`(?i)^\s*create\s+(?:or\s+replace\s+)?(?:unique\s+)?(?:table|view|index|function|procedure)\s+(?:if\s+not\s+exists\s+)?([A-Za-z_][A-Za-z0-9_.]*)`)
	hclSymIdentRe      = regexp.MustCompile(`^\s*(?:resource|data|module)\s+"[^"]*"(?:\s+"([^"]*)")?`)
	modifierPrefixRe   = regexp.MustCompile(`^\s*(?:(?:pub(?:\([^)]*\))?|public|private|protected|internal|static|abstract|override|final|sealed|virtual|inline|constexpr|extern|export|default|async|suspend|unsafe|const|readonly)\s+)*`)
)

const (
	importDemoteFactor      = 0.65
	defBoostFactor          = 1.35
	symbolDefBoostFactor    = 1.85
	exactLiteralBoostFactor = 2.5

	roleDef    = "def"
	roleImport = "import"
	roleRef    = "ref"
)

func classifyCodeLine(line string, inImportBlock bool) (role string, nextInImportBlock bool) {
	if inImportBlock {
		if strings.ContainsAny(line, ")}") {
			return roleImport, false
		}
		return roleImport, true
	}
	if importBlockStartRe.MatchString(line) {
		return roleImport, true
	}
	if importLineRe.MatchString(line) {
		return roleImport, false
	}
	if defLineRe.MatchString(line) || sqlDefLineRe.MatchString(line) || hclDefLineRe.MatchString(line) {
		return roleDef, false
	}
	return roleRef, false
}

func extractSymbolFromDefLine(line string) string {
	if m := goMethodSymRe.FindStringSubmatch(line); len(m) == 2 {
		return m[1]
	}
	if m := sqlSymIdentRe.FindStringSubmatch(line); len(m) == 2 {
		return m[1]
	}
	if m := hclSymIdentRe.FindStringSubmatch(line); len(m) >= 2 && m[1] != "" {
		return m[1]
	}
	stripped := modifierPrefixRe.ReplaceAllString(line, "")
	if m := defSymIdentRe.FindStringSubmatch(stripped); len(m) == 2 {
		return m[1]
	}
	return ""
}

// classifyHitRole returns the hit line's semantic role ("def", "import", or
// "ref") and optional declared symbol name. Path-only hits omit both.
func classifyHitRole(content string, startLine, hitLine int, match string) (string, string) {
	if match == "path" || hitLine <= 0 || hitLine < startLine {
		return "", ""
	}
	inImportBlock := false
	lineNum := startLine
	for line := range strings.SplitSeq(content, "\n") {
		role, nextBlock := classifyCodeLine(line, inImportBlock)
		if lineNum == hitLine {
			if role == roleDef {
				return roleDef, extractSymbolFromDefLine(line)
			}
			return role, ""
		}
		inImportBlock = nextBlock
		lineNum++
	}
	return roleRef, ""
}

func hasNonWordRune(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func symbolMatchesAllTerms(sym string, lowerTerms [][]rune) bool {
	if sym == "" || len(lowerTerms) == 0 {
		return false
	}
	symRunes := []rune(sym)
	for _, term := range lowerTerms {
		if indexRunesFold(symRunes, term) < 0 {
			return false
		}
	}
	return true
}

// applySymbolScoring adjusts negative BM25 scores in-place so production
// declarations and literal-query matches outrank import blocks and test
// call sites before per-file deduplication.
func (c pathClassifier) applySymbolScoring(candidates []domain.SearchResultDB, keyword string, terms []string) {
	if len(candidates) == 0 || len(terms) == 0 {
		return
	}
	lowerTerms := make([][]rune, 0, len(terms))
	for _, t := range terms {
		if t != "" {
			lowerTerms = append(lowerTerms, []rune(strings.ToLower(t)))
		}
	}
	if len(lowerTerms) == 0 {
		return
	}

	trimmed := strings.TrimSpace(keyword)
	isLiteralQuery := trimmed != "" && (len(terms) > 1 || hasNonWordRune(trimmed))
	isImportQuery := false
	if trimmed != "" {
		qRole, _ := classifyCodeLine(trimmed, false)
		isImportQuery = qRole == roleImport
	}

	for i := range candidates {
		k := c.classify(candidates[i].Filepath)
		if k != kindCode && k != kindTest {
			continue
		}
		if isLiteralQuery && strings.Contains(candidates[i].Content, trimmed) {
			candidates[i].Score *= exactLiteralBoostFactor
		}

		matchedLines := 0
		importLines := 0
		hasDef := false
		hasSymbolDef := false
		inImportBlock := false
		for line := range strings.SplitSeq(candidates[i].Content, "\n") {
			role, nextBlock := classifyCodeLine(line, inImportBlock)
			inImportBlock = nextBlock
			if firstTermRuneIndex(line, lowerTerms) < 0 {
				continue
			}
			matchedLines++
			switch role {
			case roleImport:
				importLines++
			case roleDef:
				hasDef = true
				if !hasSymbolDef && symbolMatchesAllTerms(extractSymbolFromDefLine(line), lowerTerms) {
					hasSymbolDef = true
				}
			}
		}
		if matchedLines == 0 {
			continue
		}
		if !isImportQuery && importLines*2 >= matchedLines {
			candidates[i].Score *= importDemoteFactor
		} else if k == kindCode {
			if hasSymbolDef {
				candidates[i].Score *= symbolDefBoostFactor
			} else if hasDef {
				candidates[i].Score *= defBoostFactor
			}
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Score < candidates[j].Score
	})
}

// orderByKind filters and orders candidates using soft BM25 multipliers
// (Code 1.0x, Test 0.6x, Docs 0.35x, Assets 0.1x) when kindAll is used, so
// strong exact matches in tests or docs can outrank weak 1-token code noise
// while preserving code-first preference on equal matches.
func orderByKind(candidates []domain.SearchResultDB, kind fileKind) []domain.SearchResultDB {
	return (pathClassifier{}).orderByKind(candidates, kind)
}

func (c pathClassifier) orderByKind(candidates []domain.SearchResultDB, kind fileKind) []domain.SearchResultDB {
	if kind != kindAll {
		return c.filterKind(candidates, kind)
	}
	return c.sortBySoftKindScore(candidates)
}
