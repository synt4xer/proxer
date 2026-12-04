package tools

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
)

type pathFilter struct {
	prefix string
	glob   string
	lang   string
}

func buildPathFilter(rawPrefix, rawGlob, rawLang string) (pathFilter, error) {
	prefix, err := parsePathPrefix(rawPrefix)
	if err != nil {
		return pathFilter{}, err
	}
	glob, err := parseGlob(rawGlob)
	if err != nil {
		return pathFilter{}, err
	}
	lang, ok := config.NormalizeLanguage(rawLang)
	if !ok {
		return pathFilter{}, fmt.Errorf("unknown language %q", rawLang)
	}
	return pathFilter{
		prefix: prefix,
		glob:   glob,
		lang:   lang,
	}, nil
}

func (f pathFilter) hasPostFilter(kind fileKind) bool {
	return f.glob != "" || f.lang != "" || kind == kindTest
}

func (f pathFilter) matches(relPath string) bool {
	if f.prefix != "" && !matchPathPrefix(relPath, f.prefix) {
		return false
	}
	if f.glob != "" && !matchGlob(f.glob, relPath) {
		return false
	}
	if f.lang != "" && !config.MatchesLanguage(path.Base(filepath.ToSlash(relPath)), f.lang) {
		return false
	}
	return true
}

func (f pathFilter) filterCandidates(candidates []domain.SearchResultDB) []domain.SearchResultDB {
	if f.prefix == "" && f.glob == "" && f.lang == "" {
		return candidates
	}
	kept := make([]domain.SearchResultDB, 0, len(candidates))
	for _, c := range candidates {
		if f.matches(c.Filepath) {
			kept = append(kept, c)
		}
	}
	return kept
}

// parsePathPrefix normalizes a root-relative path prefix and rejects traversal
// or absolute paths.
func parsePathPrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	slash := filepath.ToSlash(trimmed)
	if strings.HasPrefix(slash, "/") {
		return "", fmt.Errorf("path prefix %q must be root-relative", raw)
	}
	clean := path.Clean(slash)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path prefix %q must stay inside the project root", raw)
	}
	if clean == "." {
		return "", nil
	}
	return strings.TrimSuffix(clean, "/"), nil
}

func matchPathPrefix(relPath, prefix string) bool {
	if prefix == "" {
		return true
	}
	norm := filepath.ToSlash(relPath)
	return norm == prefix || strings.HasPrefix(norm, prefix+"/")
}

func parseGlob(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	slash := strings.TrimPrefix(filepath.ToSlash(trimmed), "./")
	if strings.HasPrefix(slash, "/") {
		return "", fmt.Errorf("glob %q must be root-relative", raw)
	}
	for seg := range strings.SplitSeq(slash, "/") {
		if seg == ".." {
			return "", fmt.Errorf("glob %q must stay inside the project root", raw)
		}
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, "a"); err != nil {
			return "", fmt.Errorf("invalid glob %q: %w", raw, err)
		}
	}
	return slash, nil
}

// matchGlob matches relPath against a validated glob pattern, supporting **
// across directory boundaries. Patterns without '/' match the basename.
func matchGlob(pattern, relPath string) bool {
	if pattern == "" {
		return true
	}
	norm := filepath.ToSlash(relPath)
	if !strings.Contains(pattern, "/") {
		matched, err := path.Match(pattern, path.Base(norm))
		return err == nil && matched
	}
	patSegs := strings.Split(pattern, "/")
	pathSegs := strings.Split(norm, "/")
	return matchGlobSegs(patSegs, pathSegs)
}

func matchGlobSegs(patSegs, pathSegs []string) bool {
	for len(patSegs) > 0 {
		if patSegs[0] == "**" {
			for len(patSegs) > 1 && patSegs[1] == "**" {
				patSegs = patSegs[1:]
			}
			if len(patSegs) == 1 {
				return true
			}
			for i := 0; i <= len(pathSegs); i++ {
				if matchGlobSegs(patSegs[1:], pathSegs[i:]) {
					return true
				}
			}
			return false
		}
		if len(pathSegs) == 0 {
			return false
		}
		matched, err := path.Match(patSegs[0], pathSegs[0])
		if err != nil || !matched {
			return false
		}
		patSegs = patSegs[1:]
		pathSegs = pathSegs[1:]
	}
	return len(pathSegs) == 0
}
