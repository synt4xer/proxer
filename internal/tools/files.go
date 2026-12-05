package tools

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/filesystem"
)

const (
	defaultFilesLimit    = 100
	maxFilesLimit        = 1000
	maxFilesPayloadBytes = 32 * 1024
)

type FilesOptions struct {
	Ctx              context.Context
	ReadOnly         bool
	IgnoredDirs      []string
	IndexSensitive   bool
	CustomExtensions map[string]config.FileKind
	CustomExactNames map[string]config.FileKind
	PathPrefix       string
	Glob             string
	Lang             string
	Kind             string
	MaxDepth         int
	Limit            int
}

func clampFilesLimit(limit int) int {
	switch {
	case limit <= 0:
		return defaultFilesLimit
	case limit > maxFilesLimit:
		return maxFilesLimit
	}
	return limit
}

// PerformFiles discovers eligible project files under root without acquiring a
// database write lock. Results are sorted lexicographically and bounded by both
// Limit (default 100) and a 32 KB payload budget.
func PerformFiles(root string, opts FilesOptions) (domain.FilesResponse, error) {
	matched, ignoredDirs, err := discoverFiles(root, opts)
	if err != nil {
		return domain.FilesResponse{}, err
	}

	limit := clampFilesLimit(opts.Limit)
	total := len(matched)
	truncated := total > limit
	if len(matched) > limit {
		matched = matched[:limit]
	}

	files := make([]string, 0, len(matched))
	usedBytes := len(root) + 128
	for _, f := range matched {
		entryBytes := len(f) + 4
		if len(files) > 0 && usedBytes+entryBytes > maxFilesPayloadBytes {
			truncated = true
			break
		}
		usedBytes += entryBytes
		files = append(files, f)
	}

	resp := domain.FilesResponse{
		Root:        root,
		Total:       total,
		Truncated:   truncated,
		IgnoredDirs: ignoredDirs,
		Files:       files,
	}
	if opts.ReadOnly {
		resp.Stale = true
		resp.StaleReason = "readonly"
	}
	return resp, nil
}

func discoverFiles(root string, opts FilesOptions) ([]string, int, error) {
	if opts.MaxDepth < 0 {
		return nil, 0, fmt.Errorf("max-depth must be >= 0, got %d", opts.MaxDepth)
	}
	kind, err := parseKind(opts.Kind)
	if err != nil {
		return nil, 0, err
	}
	filter, err := buildPathFilter(opts.PathPrefix, opts.Glob, opts.Lang)
	if err != nil {
		return nil, 0, err
	}

	classifier := pathClassifier{
		customExts:  opts.CustomExtensions,
		customNames: opts.CustomExactNames,
	}
	matcher := filesystem.NewIgnoreMatcher(root, opts.IgnoredDirs)

	var matched []string
	ignoredDirs := 0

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
				ignoredDirs++
				return filepath.SkipDir
			}
			if opts.MaxDepth > 0 && strings.Count(rel, "/")+1 >= opts.MaxDepth {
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
		if !kindMatchesFilter(classifier.classify(rel), kind) {
			return nil
		}

		info, infoErr := d.Info()
		if infoErr != nil || info.Size() > config.MaxFileSize {
			return nil
		}

		matched = append(matched, rel)
		return nil
	})
	if walkErr != nil {
		return nil, 0, walkErr
	}

	sort.Strings(matched)
	return matched, ignoredDirs, nil
}
