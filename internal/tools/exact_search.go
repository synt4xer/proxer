package tools

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/filesystem"
	"github.com/synt4xer/proxer/internal/indexer"
)

const (
	searchModeFTS     = "fts"
	searchModeLiteral = "literal"
	searchModeRegex   = "regex"
)

func parseSearchMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", searchModeFTS:
		return searchModeFTS, nil
	case searchModeLiteral:
		return searchModeLiteral, nil
	case searchModeRegex:
		return searchModeRegex, nil
	default:
		return "", fmt.Errorf("invalid search mode %q: expected fts, literal, or regex", mode)
	}
}

type exactMatch struct {
	absPath   string
	relPath   string
	startLine int
	endLine   int
	hitLine   int
	snippet   string
	role      string
	symbol    string
	score     float64
	kind      fileKind
}

type lineMatcher func(line string) (startByte, endByte int, ok bool)

func buildLineMatcher(keyword, mode string, ignoreCase bool) (lineMatcher, error) {
	if mode == searchModeLiteral {
		if !ignoreCase {
			return func(line string) (int, int, bool) {
				idx := strings.Index(line, keyword)
				if idx < 0 {
					return 0, 0, false
				}
				return idx, idx + len(keyword), true
			}, nil
		}
		lowerNeedle := strings.ToLower(keyword)
		return func(line string) (int, int, bool) {
			idx := strings.Index(strings.ToLower(line), lowerNeedle)
			if idx < 0 {
				return 0, 0, false
			}
			// Lowercasing can change byte length on rare Unicode, so clamp endByte.
			end := min(len(line), idx+len(keyword))
			return idx, end, true
		}, nil
	}

	pattern := keyword
	if ignoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid regex %q: %w", keyword, err)
	}
	return func(line string) (int, int, bool) {
		loc := re.FindStringIndex(line)
		if loc == nil {
			return 0, 0, false
		}
		return loc[0], loc[1], true
	}, nil
}

func performExactSearch(root, keyword, mode string, kind fileKind, filter pathFilter, classifier pathClassifier, opts SearchOptions) (domain.SearchResponse, error) {
	response := domain.SearchResponse{
		Root:           root,
		IndexSensitive: opts.IndexSensitive,
		Results:        make([]domain.SearchResultJSON, 0),
	}

	if keyword == "" {
		return response, nil
	}

	matchLine, err := buildLineMatcher(keyword, mode, opts.IgnoreCase)
	if err != nil {
		return domain.SearchResponse{}, err
	}

	limit := clampLimit(opts.Limit)
	maxPerFile := clampMaxPerFile(opts.MaxPerFile)
	chunkSize := indexer.Chunking().Size
	if chunkSize <= 0 {
		chunkSize = 60
	}

	matcher := filesystem.NewIgnoreMatcher(root, opts.IgnoredDirs)
	var candidates []exactMatch
	totalChunks := 0

	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if opts.Ctx != nil && opts.Ctx.Err() != nil {
			return opts.Ctx.Err()
		}
		if err != nil {
			if p == root {
				return fmt.Errorf("failed to walk the project root %s: %w", root, err)
			}
			return nil
		}

		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)

		if d.IsDir() {
			if p == root {
				return nil
			}
			if matcher.IsDirIgnored(rel) {
				return filepath.SkipDir
			}
			matcher.LoadDir(rel)
			return nil
		}

		if strings.HasPrefix(d.Name(), config.DBFile) || matcher.IsFileIgnored(rel) {
			return nil
		}
		if ok, _ := filesystem.IsIndexableFileNameWithRules(d.Name(), opts.IndexSensitive, opts.CustomExtensions, opts.CustomExactNames); !ok {
			return nil
		}
		if !filter.matches(rel) {
			return nil
		}

		fk := classifier.classify(rel)
		if !kindMatchesFilter(fk, kind) {
			return nil
		}

		info, infoErr := d.Info()
		if infoErr != nil || info.Size() > config.MaxFileSize {
			return nil
		}

		data, readErr := os.ReadFile(p)
		if readErr != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		lines, ok := indexer.PrepareContentForIndex(data, config.MaxLineWidth)
		if !ok {
			return nil
		}

		fileMatches := scanLinesForExactMatches(p, rel, lines, fk, chunkSize, maxPerFile, matchLine)
		totalChunks += len(fileMatches)
		candidates = append(candidates, fileMatches...)
		return nil
	})
	if walkErr != nil {
		return domain.SearchResponse{}, walkErr
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score < candidates[j].score
		}
		if candidates[i].relPath != candidates[j].relPath {
			return candidates[i].relPath < candidates[j].relPath
		}
		return candidates[i].hitLine < candidates[j].hitLine
	})

	response.Total = totalChunks
	truncated := len(candidates) > limit
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	hashes := make(map[string]string, len(candidates))
	usedBytes := 0
	for _, c := range candidates {
		hash, ok := hashes[c.relPath]
		if !ok {
			if data, err := os.ReadFile(c.absPath); err == nil {
				hash = indexer.ContentHash(data)
			}
			hashes[c.relPath] = hash
		}

		item := domain.SearchResultJSON{
			Root:     root,
			Filepath: c.relPath,
			Chunk:    fmt.Sprintf("%d-%d", c.startLine, c.endLine),
			Line:     c.hitLine,
			Snippet:  c.snippet,
			Match:    "content",
			Role:     c.role,
			Symbol:   c.symbol,
			Hash:     hash,
		}
		itemBytes := len(item.Root) + len(item.Filepath) + len(item.Chunk) + len(item.Snippet) + len(item.Hash) + len(item.Role) + len(item.Symbol) + 64
		if len(response.Results) > 0 && usedBytes+itemBytes > config.MaxReadBytes {
			truncated = true
			break
		}
		usedBytes += itemBytes
		response.Results = append(response.Results, item)
	}
	response.Truncated = truncated
	return response, nil
}

func kindMatchesFilter(fk, filter fileKind) bool {
	switch filter {
	case kindAll:
		return true
	case kindCode:
		return fk == kindCode || fk == kindTest
	default:
		return fk == filter
	}
}

func scanLinesForExactMatches(absPath, relPath string, lines []string, fk fileKind, chunkSize, maxPerFile int, matchLine lineMatcher) []exactMatch {
	var out []exactMatch
	inImportBlock := false
	lastEndLine := 0

	for idx, rawLine := range lines {
		lineNum := idx + 1
		role := roleRef
		if fk == kindCode || fk == kindTest {
			var nextBlock bool
			role, nextBlock = classifyCodeLine(rawLine, inImportBlock)
			inImportBlock = nextBlock
		}

		startByte, endByte, matched := matchLine(rawLine)
		if !matched {
			continue
		}
		if lineNum <= lastEndLine {
			continue
		}
		if len(out) >= maxPerFile {
			break
		}

		startLine := max(1, lineNum-15)
		if startLine <= lastEndLine {
			startLine = lastEndLine + 1
		}
		endLine := min(len(lines), startLine+chunkSize-1)
		lastEndLine = endLine

		chunkContent := strings.Join(lines[startLine-1:endLine], "\n")
		snippet := buildExactSnippet(chunkContent, startLine, lineNum, startByte, endByte)

		symbol := ""
		if role == roleDef {
			symbol = extractSymbolFromDefLine(rawLine)
		}

		score := -1.0 * kindMultiplier(fk)
		switch role {
		case roleDef:
			score *= defBoostFactor
		case roleImport:
			score *= importDemoteFactor
		}

		out = append(out, exactMatch{
			absPath:   absPath,
			relPath:   relPath,
			startLine: startLine,
			endLine:   endLine,
			hitLine:   lineNum,
			snippet:   snippet,
			role:      role,
			symbol:    symbol,
			score:     score,
			kind:      fk,
		})
	}
	return out
}

func buildExactSnippet(chunkContent string, startLine, hitLine, startByte, endByte int) string {
	lines := strings.Split(chunkContent, "\n")
	hitIdx := hitLine - startLine
	if hitIdx < 0 || hitIdx >= len(lines) {
		return leadingSnippet(chunkContent, snippetTargetRunes)
	}

	line := lines[hitIdx]
	if startByte < 0 || endByte < startByte || endByte > len(line) {
		return leadingSnippet(chunkContent, snippetTargetRunes)
	}

	highlightedLine := line[:startByte] + "<b>" + line[startByte:endByte] + "</b>" + line[endByte:]
	lines[hitIdx] = highlightedLine

	// Compute rune offset of hitLine start inside chunkContent.
	prefixRunes := 0
	for i := 0; i < hitIdx; i++ {
		prefixRunes += utf8.RuneCountInString(lines[i]) + 1
	}
	matchRune := prefixRunes + utf8.RuneCountInString(line[:startByte])

	full := strings.Join(lines, "\n")
	runes := []rune(full)
	total := len(runes)
	if total <= snippetTargetRunes {
		return full
	}

	startRune := max(0, matchRune-snippetTargetRunes/3)
	endRune := min(total, startRune+snippetTargetRunes)
	if endRune == total {
		startRune = max(0, endRune-snippetTargetRunes)
	}

	var b strings.Builder
	if startRune > 0 {
		b.WriteString("...")
	}
	b.WriteString(string(runes[startRune:endRune]))
	if endRune < total {
		b.WriteString("...")
	}
	return b.String()
}
