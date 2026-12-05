package tools

import (
	"fmt"
	"os"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/outline"
)

type cachedBatchFile struct {
	data      []byte
	extracted *outline.Result
}

// PerformBatchRead reads an ordered list of line-range or symbol targets under
// a single shared config.MaxReadBytes (64 KB) budget with zero SQLite access.
// When the budget is reached, the active target is truncated on a whole-line
// boundary with next_start populated, and any unread targets are returned in
// OmittedTargets.
func PerformBatchRead(root string, targets []domain.BatchReadTarget) (domain.BatchReadResultJSON, error) {
	if len(targets) == 0 {
		return domain.BatchReadResultJSON{}, fmt.Errorf("targets cannot be empty")
	}

	for i, target := range targets {
		if target.Filepath == "" {
			return domain.BatchReadResultJSON{}, fmt.Errorf("target[%d]: filepath cannot be empty", i)
		}
		if target.Symbol != "" && (target.StartLine != 0 || target.EndLine != 0) {
			return domain.BatchReadResultJSON{}, fmt.Errorf("target[%d]: symbol cannot be combined with start_line or end_line", i)
		}
	}

	cache := make(map[string]*cachedBatchFile, len(targets))
	results := make([]domain.ReadResultJSON, 0, len(targets))
	var omitted []domain.BatchReadTarget
	remaining := config.MaxReadBytes
	totalBytes := 0
	truncated := false

	for i, target := range targets {
		if remaining <= 0 {
			truncated = true
			omitted = append(omitted, targets[i:]...)
			break
		}

		resolved, err := resolvePath(root, target.Filepath)
		if err != nil {
			return domain.BatchReadResultJSON{}, err
		}

		entry, ok := cache[resolved]
		if !ok {
			data, readErr := os.ReadFile(resolved)
			if readErr != nil {
				if os.IsNotExist(readErr) {
					return domain.BatchReadResultJSON{}, fmt.Errorf("file '%s' not found. It may have been deleted", target.Filepath)
				}
				return domain.BatchReadResultJSON{}, fmt.Errorf("failed to open file: %w", readErr)
			}
			entry = &cachedBatchFile{data: data}
			cache[resolved] = entry
		}

		startLine, endLine := target.StartLine, target.EndLine
		var approx, partial bool
		if target.Symbol != "" {
			if entry.extracted == nil {
				ex, exErr := outline.Extract(target.Filepath, entry.data)
				if exErr != nil {
					return domain.BatchReadResultJSON{}, exErr
				}
				entry.extracted = &ex
			}
			sym, symErr := resolveSymbol(target.Filepath, target.Symbol, entry.extracted.Symbols)
			if symErr != nil {
				return domain.BatchReadResultJSON{}, symErr
			}
			startLine = sym.StartLine
			endLine = sym.EndLine
			approx = entry.extracted.Approximate
			partial = entry.extracted.PartialParse
		} else {
			if startLine <= 0 {
				startLine = 1
			}
			if endLine <= 0 {
				endLine = 60
			}
		}

		res, budgetExhausted, readErr := readDataWithBudget(
			root,
			target.Filepath,
			entry.data,
			startLine,
			endLine,
			ReadOptions{Numbered: target.Numbered},
			remaining,
			i == 0,
		)
		if readErr != nil {
			return domain.BatchReadResultJSON{}, readErr
		}
		res.Approximate = approx
		res.PartialParse = partial

		// If a subsequent target could not fit even a single line in the remaining
		// budget, treat it (and all remaining targets) as unread.
		if budgetExhausted && res.EndLine == 0 && i > 0 {
			truncated = true
			omitted = append(omitted, targets[i:]...)
			break
		}

		results = append(results, res)
		totalBytes += len(res.Content)
		remaining -= len(res.Content)
		if res.Truncated {
			truncated = true
		}
		if budgetExhausted {
			truncated = true
			if i+1 < len(targets) {
				omitted = append(omitted, targets[i+1:]...)
			}
			break
		}
	}

	return domain.BatchReadResultJSON{
		Root:           root,
		Truncated:      truncated,
		TotalBytes:     totalBytes,
		Results:        results,
		OmittedTargets: omitted,
	}, nil
}
