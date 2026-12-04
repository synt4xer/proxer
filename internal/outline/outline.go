package outline

import (
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/synt4xer/proxer/internal/config"
)

const (
	EngineGoAST      = "go/ast"
	EngineStructured = "structured"
	EngineHeuristic  = "heuristic"
	EngineTreeSitter = "tree-sitter"
)

// Symbol describes a single structural declaration or section in a source file.
type Symbol struct {
	Name          string `json:"name"`
	QualifiedName string `json:"qualified_name"`
	Kind          string `json:"kind"`
	Signature     string `json:"signature,omitempty"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	NameLine      int    `json:"name_line"`
	NameColumn    int    `json:"name_column"`
}

// Result is the output of an outline extraction pass.
type Result struct {
	Language     string   `json:"language"`
	Engine       string   `json:"engine"`
	Approximate  bool     `json:"approximate"`
	PartialParse bool     `json:"partial_parse"`
	Symbols      []Symbol `json:"symbols"`
}

// Extractor extracts structural symbols from file content.
type Extractor interface {
	Extract(path string, content []byte) (Result, error)
}

// Extract dispatches to the highest-fidelity available extractor for path.
func Extract(path string, content []byte) (Result, error) {
	lang := DetectLanguage(path)
	switch lang {
	case "go":
		return (goExtractor{}).Extract(path, content)
	case "markdown":
		return (markdownExtractor{}).Extract(path, content)
	case "json":
		return (jsonExtractor{}).Extract(path, content)
	default:
		if tsLang, ok := treeSitterLanguage(path, lang); ok {
			return (treeSitterExtractor{language: lang, grammar: tsLang}).Extract(path, content)
		}
		return (heuristicExtractor{language: lang}).Extract(path, content)
	}
}

// DetectLanguage resolves the canonical language name for a file path.
func DetectLanguage(path string) string {
	base := filepath.Base(path)
	if spec, ok := config.LookupFileSpec(base); ok {
		return spec.Language
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(base), "."))
	if ext != "" {
		if norm, ok := config.NormalizeLanguage(ext); ok && norm != "" {
			return norm
		}
		return ext
	}
	return "unknown"
}

// utf16Column returns the 1-based UTF-16 column for byteOffset within line.
func utf16Column(line string, byteOffset int) int {
	if byteOffset <= 0 {
		return 1
	}
	if byteOffset > len(line) {
		byteOffset = len(line)
	}
	col := 1
	for _, r := range line[:byteOffset] {
		col += utf16.RuneLen(r)
	}
	return col
}
