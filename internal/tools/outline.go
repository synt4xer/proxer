package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
	"github.com/synt4xer/proxer/internal/outline"
)

// PerformOutline extracts a structural symbol outline for a single file within root,
// enforcing config.MaxReadBytes on the serialized JSON envelope with zero SQLite access.
func PerformOutline(root, path string) (domain.OutlineResultJSON, error) {
	resolved, err := resolvePath(root, path)
	if err != nil {
		return domain.OutlineResultJSON{}, err
	}

	data, err := os.ReadFile(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return domain.OutlineResultJSON{}, fmt.Errorf("file '%s' not found. It may have been deleted", path)
		}
		return domain.OutlineResultJSON{}, fmt.Errorf("failed to open file: %w", err)
	}

	extracted, err := outline.Extract(path, data)
	if err != nil {
		return domain.OutlineResultJSON{}, err
	}
	if extracted.Symbols == nil {
		extracted.Symbols = []outline.Symbol{}
	}

	res := domain.OutlineResultJSON{
		Root:         root,
		Filepath:     path,
		Language:     extracted.Language,
		TotalLines:   countLines(data),
		Engine:       extracted.Engine,
		Approximate:  extracted.Approximate,
		PartialParse: extracted.PartialParse,
		Hash:         indexer.ContentHash(data),
		Symbols:      extracted.Symbols,
	}

	return capOutlinePayload(res, config.MaxReadBytes), nil
}

// PerformReadSymbol resolves a bare or qualified symbol name via internal/outline
// and reads its exact line span through the bounded read pipeline.
func PerformReadSymbol(root, path, symbol string, opts ReadOptions) (domain.ReadResultJSON, error) {
	if symbol == "" {
		return domain.ReadResultJSON{}, fmt.Errorf("symbol cannot be empty")
	}

	resolved, err := resolvePath(root, path)
	if err != nil {
		return domain.ReadResultJSON{}, err
	}

	data, err := os.ReadFile(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return domain.ReadResultJSON{}, fmt.Errorf("file '%s' not found. It may have been deleted", path)
		}
		return domain.ReadResultJSON{}, fmt.Errorf("failed to open file: %w", err)
	}

	extracted, err := outline.Extract(path, data)
	if err != nil {
		return domain.ReadResultJSON{}, err
	}

	sym, err := resolveSymbol(path, symbol, extracted.Symbols)
	if err != nil {
		return domain.ReadResultJSON{}, err
	}

	res, err := readDataWithOptions(root, path, data, sym.StartLine, sym.EndLine, opts)
	if err != nil {
		return domain.ReadResultJSON{}, err
	}
	res.Approximate = extracted.Approximate
	res.PartialParse = extracted.PartialParse
	return res, nil
}

func resolveSymbol(path, query string, symbols []outline.Symbol) (outline.Symbol, error) {
	var qMatches []outline.Symbol
	for _, s := range symbols {
		if s.QualifiedName == query {
			qMatches = append(qMatches, s)
		}
	}
	if len(qMatches) == 1 {
		return qMatches[0], nil
	}
	if len(qMatches) > 1 {
		return outline.Symbol{}, ambiguousSymbolError(path, query, qMatches)
	}

	var nameMatches []outline.Symbol
	for _, s := range symbols {
		if s.Name == query {
			nameMatches = append(nameMatches, s)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		return outline.Symbol{}, ambiguousSymbolError(path, query, nameMatches)
	}

	return outline.Symbol{}, fmt.Errorf("symbol %q not found in %s", query, path)
}

func ambiguousSymbolError(path, query string, candidates []outline.Symbol) error {
	payload, _ := json.Marshal(candidates)
	return fmt.Errorf("ambiguous symbol %q in %s (%d matches): %s", query, path, len(candidates), string(payload))
}

func capOutlinePayload(res domain.OutlineResultJSON, maxBytes int) domain.OutlineResultJSON {
	encoded, err := json.Marshal(res)
	if err != nil || len(encoded) <= maxBytes || len(res.Symbols) == 0 {
		return res
	}

	all := res.Symbols
	lo, hi := 0, len(all)
	best := 0
	for lo <= hi {
		mid := lo + (hi-lo)/2
		res.Symbols = all[:mid]
		res.Truncated = mid < len(all)
		b, err := json.Marshal(res)
		if err == nil && len(b) <= maxBytes {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	res.Symbols = all[:best]
	res.Truncated = best < len(all)
	return res
}

func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}
