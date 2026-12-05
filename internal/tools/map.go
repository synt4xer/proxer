package tools

import (
	"context"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
	"github.com/synt4xer/proxer/internal/outline"
)

const maxMapOutlineWindow = 128

type MapOptions struct {
	Ctx              context.Context
	IgnoredDirs      []string
	IndexSensitive   bool
	CustomExtensions map[string]config.FileKind
	CustomExactNames map[string]config.FileKind
	PathPrefix       string
	Glob             string
	Lang             string
	MaxBytes         int
	MaxDepth         int
}

func clampMapMaxBytes(maxBytes int) int {
	switch {
	case maxBytes <= 0:
		return config.DefaultMapMaxBytes
	case maxBytes > config.MaxMapMaxBytes:
		return config.MaxMapMaxBytes
	default:
		return maxBytes
	}
}

type mapCandidate struct {
	rel        string
	kind       fileKind
	depth      int
	entrypoint bool
	entry      *domain.MapFileEntry
	symCount   int
}

var entrypointStems = map[string]struct{}{
	"main":     {},
	"index":    {},
	"app":      {},
	"server":   {},
	"mod":      {},
	"lib":      {},
	"init":     {},
	"__init__": {},
	"package":  {},
	"cmd":      {},
	"readme":   {},
}

func isEntrypointPath(rel string) bool {
	base := strings.ToLower(filepath.Base(rel))
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	_, ok := entrypointStems[stem]
	return ok
}

func kindLabel(k fileKind) string {
	switch k {
	case kindCode:
		return "code"
	case kindTest:
		return "test"
	case kindDocs:
		return "docs"
	default:
		return "assets"
	}
}

func selectMapSymbols(lang string, syms []outline.Symbol) []domain.MapSymbolEntry {
	if len(syms) == 0 {
		return nil
	}

	var topLevel []outline.Symbol
	for _, s := range syms {
		if s.QualifiedName == "" || s.QualifiedName == s.Name {
			topLevel = append(topLevel, s)
		}
	}
	if len(topLevel) == 0 {
		topLevel = syms
	}

	// For Go files, prefer exported top-level declarations when any exist.
	if lang == "go" {
		var exported []outline.Symbol
		for _, s := range topLevel {
			r, _ := utf8.DecodeRuneInString(s.Name)
			if r != utf8.RuneError && unicode.IsUpper(r) {
				exported = append(exported, s)
			}
		}
		if len(exported) > 0 {
			topLevel = exported
		}
	}

	out := make([]domain.MapSymbolEntry, 0, len(topLevel))
	for _, s := range topLevel {
		out = append(out, domain.MapSymbolEntry{
			Name:       s.Name,
			Kind:       s.Kind,
			Signature:  s.Signature,
			StartLine:  s.StartLine,
			EndLine:    s.EndLine,
			NameLine:   s.NameLine,
			NameColumn: s.NameColumn,
		})
	}
	return out
}

// PerformMap builds a token-budgeted polyglot repository map combining bounded
// file discovery with structural outlines, strictly capped to opts.MaxBytes
// (default 4096, hard ceiling 16384) with zero SQLite access.
func PerformMap(root string, opts MapOptions) (domain.MapResultJSON, error) {
	maxBytes := clampMapMaxBytes(opts.MaxBytes)

	matched, ignoredDirs, err := discoverFiles(root, FilesOptions{
		Ctx:              opts.Ctx,
		IgnoredDirs:      opts.IgnoredDirs,
		IndexSensitive:   opts.IndexSensitive,
		CustomExtensions: opts.CustomExtensions,
		CustomExactNames: opts.CustomExactNames,
		PathPrefix:       opts.PathPrefix,
		Glob:             opts.Glob,
		Lang:             opts.Lang,
		Kind:             "all",
		MaxDepth:         opts.MaxDepth,
	})
	if err != nil {
		return domain.MapResultJSON{}, err
	}

	classifier := pathClassifier{
		customExts:  opts.CustomExtensions,
		customNames: opts.CustomExactNames,
	}

	candidates := make([]mapCandidate, 0, len(matched))
	for _, rel := range matched {
		candidates = append(candidates, mapCandidate{
			rel:        rel,
			kind:       classifier.classify(rel),
			depth:      strings.Count(rel, "/"),
			entrypoint: isEntrypointPath(rel),
		})
	}

	// Preliminary deterministic order: KindCode -> KindTest -> KindDocs -> KindAssets,
	// shallower paths first, architectural entrypoints first, then lexicographical.
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		if a.entrypoint != b.entrypoint {
			return a.entrypoint
		}
		return a.rel < b.rel
	})

	window := min(len(candidates), maxMapOutlineWindow)
	for i := range window {
		c := &candidates[i]
		resolved, resErr := resolvePath(root, c.rel)
		if resErr != nil {
			continue
		}
		data, readErr := os.ReadFile(resolved)
		if readErr != nil {
			continue
		}
		extracted, exErr := outline.Extract(c.rel, data)
		if exErr != nil {
			continue
		}
		syms := selectMapSymbols(extracted.Language, extracted.Symbols)
		c.symCount = len(syms)
		c.entry = &domain.MapFileEntry{
			Filepath:     c.rel,
			Language:     extracted.Language,
			Kind:         kindLabel(c.kind),
			Hash:         indexer.ContentHash(data),
			Approximate:  extracted.Approximate,
			PartialParse: extracted.PartialParse,
			Symbols:      syms,
		}
	}

	// Refine order within the outlined window: files with non-trivial symbols
	// rank ahead of zero-symbol files at the same kind/depth tier.
	sort.SliceStable(candidates[:window], func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		if a.entrypoint != b.entrypoint {
			return a.entrypoint
		}
		aHas, bHas := a.symCount > 0, b.symCount > 0
		if aHas != bHas {
			return aHas
		}
		if a.symCount != b.symCount {
			return a.symCount > b.symCount
		}
		return a.rel < b.rel
	})

	resp := domain.MapResultJSON{
		Root:        root,
		FilesTotal:  len(candidates),
		IgnoredDirs: ignoredDirs,
		Files:       make([]domain.MapFileEntry, 0, window),
	}

	for i := range window {
		c := candidates[i]
		if c.entry == nil {
			continue
		}
		candidateFiles := append(resp.Files, *c.entry)
		probe := resp
		probe.Files = candidateFiles
		probe.FilesShown = len(candidateFiles)
		probe.Truncated = probe.FilesShown < probe.FilesTotal

		encoded, mErr := json.Marshal(probe)
		if mErr == nil && len(encoded) <= maxBytes {
			resp.Files = candidateFiles
			continue
		}

		// Try fitting the file with fewer symbols before stopping.
		fitted, ok := fitEntrySymbols(resp, *c.entry, maxBytes)
		if ok {
			resp.Files = append(resp.Files, fitted)
		}
		resp.Truncated = true
		break
	}

	resp.FilesShown = len(resp.Files)
	if resp.FilesShown < resp.FilesTotal {
		resp.Truncated = true
	}
	return resp, nil
}

func fitEntrySymbols(base domain.MapResultJSON, entry domain.MapFileEntry, maxBytes int) (domain.MapFileEntry, bool) {
	all := entry.Symbols
	lo, hi := 0, len(all)
	best := -1
	for lo <= hi {
		mid := lo + (hi-lo)/2
		entry.Symbols = all[:mid]
		probe := base
		probe.Files = append(append([]domain.MapFileEntry(nil), base.Files...), entry)
		probe.FilesShown = len(probe.Files)
		probe.Truncated = true
		encoded, err := json.Marshal(probe)
		if err == nil && len(encoded) <= maxBytes {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best < 0 {
		return domain.MapFileEntry{}, false
	}
	entry.Symbols = all[:best]
	return entry, true
}
