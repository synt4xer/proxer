package tools

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
)

type ReadOptions struct {
	Numbered bool
}

// PerformRead returns the requested line range of a file. The path is resolved
// against root but echoed back as given, so agents can chain read and edit
// calls with the same spelling they already have in context. The hash covers
// the whole file, so edit can tell whether anything shifted since the read.
func PerformRead(root, path string, startLine, endLine int) (domain.ReadResultJSON, error) {
	return PerformReadWithOptions(root, path, startLine, endLine, ReadOptions{})
}

// PerformReadWithOptions returns the requested line range of a file with
// optional 1-based line-number prefixes ("N\tline"), enforcing config.MaxReadBytes
// against the exact formatted bytes written to Content.
func PerformReadWithOptions(root, path string, startLine, endLine int, opts ReadOptions) (domain.ReadResultJSON, error) {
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

	return readDataWithOptions(root, path, data, startLine, endLine, opts)
}

func readDataWithOptions(root, path string, data []byte, startLine, endLine int, opts ReadOptions) (domain.ReadResultJSON, error) {
	res, _, err := readDataWithBudget(root, path, data, startLine, endLine, opts, config.MaxReadBytes, true)
	return res, err
}

func readDataWithBudget(root, path string, data []byte, startLine, endLine int, opts ReadOptions, maxBytes int, allowFirstOverBudget bool) (domain.ReadResultJSON, bool, error) {
	reqStart := startLine
	if reqStart < 1 {
		reqStart = 1
	}

	reader := bufio.NewReader(bytes.NewReader(data))
	var contentBuilder bytes.Buffer
	totalLines := 0
	actualEnd := 0
	budgetExhausted := false

	for {
		line, err := reader.ReadString('\n')
		if len(line) == 0 && err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return domain.ReadResultJSON{}, false, fmt.Errorf("error reading file '%s': %w", path, err)
		}

		totalLines++
		if totalLines >= reqStart && totalLines <= endLine && !budgetExhausted {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			truncatedLine := indexer.TruncateLine(line, config.MaxLineWidth)
			formattedLine := truncatedLine
			if opts.Numbered {
				formattedLine = fmt.Sprintf("%d\t%s", totalLines, truncatedLine)
			}
			lineLen := len(formattedLine) + 1
			overBudget := contentBuilder.Len()+lineLen > maxBytes
			if overBudget && (!allowFirstOverBudget || actualEnd > 0) {
				budgetExhausted = true
			} else {
				contentBuilder.WriteString(formattedLine)
				contentBuilder.WriteByte('\n')
				actualEnd = totalLines
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return domain.ReadResultJSON{}, false, fmt.Errorf("error reading file '%s': %w", path, err)
		}
	}

	effectiveEnd := min(endLine, totalLines)
	res := domain.ReadResultJSON{
		Root:       root,
		Filepath:   path,
		TotalLines: totalLines,
		Content:    contentBuilder.String(),
		Hash:       indexer.ContentHash(data),
	}
	if actualEnd > 0 {
		res.StartLine = reqStart
		res.EndLine = actualEnd
		res.Truncated = actualEnd < effectiveEnd
		if actualEnd < totalLines {
			res.NextStart = actualEnd + 1
		}
	}

	return res, budgetExhausted, nil
}
