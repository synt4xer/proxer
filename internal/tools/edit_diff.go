package tools

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/synt4xer/proxer/internal/config"
)

const diffContextLines = 3

type diffOpKind uint8

const (
	opEqual diffOpKind = iota
	opDelete
	opInsert
)

type diffOp struct {
	kind diffOpKind
	line string
	oldI int
	newI int
}

// buildUnifiedDiff returns a compact unified diff with 3 context lines per hunk,
// hard-capped at config.MaxEditDiffBytes on whole-line boundaries.
func buildUnifiedDiff(path, beforeNorm, afterNorm string) (string, bool) {
	if beforeNorm == afterNorm {
		return "", false
	}

	oldLines := strings.Split(beforeNorm, "\n")
	newLines := strings.Split(afterNorm, "\n")

	prefixLen := 0
	for prefixLen < len(oldLines) && prefixLen < len(newLines) && oldLines[prefixLen] == newLines[prefixLen] {
		prefixLen++
	}

	suffixLen := 0
	for suffixLen < len(oldLines)-prefixLen && suffixLen < len(newLines)-prefixLen &&
		oldLines[len(oldLines)-1-suffixLen] == newLines[len(newLines)-1-suffixLen] {
		suffixLen++
	}

	midOld := oldLines[prefixLen : len(oldLines)-suffixLen]
	midNew := newLines[prefixLen : len(newLines)-suffixLen]

	ops := make([]diffOp, 0, len(oldLines)+len(midNew))
	for i := 0; i < prefixLen; i++ {
		ops = append(ops, diffOp{kind: opEqual, line: oldLines[i], oldI: i, newI: i})
	}
	midOps := computeMidDiff(midOld, midNew, prefixLen, prefixLen)
	ops = append(ops, midOps...)
	oldTailStart := len(oldLines) - suffixLen
	newTailStart := len(newLines) - suffixLen
	for i := 0; i < suffixLen; i++ {
		ops = append(ops, diffOp{
			kind: opEqual,
			line: oldLines[oldTailStart+i],
			oldI: oldTailStart + i,
			newI: newTailStart + i,
		})
	}

	lines := formatUnifiedHunks(path, ops)
	if len(lines) == 0 {
		return "", false
	}

	full := strings.Join(lines, "\n")
	if len(full) <= config.MaxEditDiffBytes {
		return full, false
	}

	cut := strings.LastIndexByte(full[:config.MaxEditDiffBytes], '\n')
	if cut <= 0 {
		return "", true
	}
	return full[:cut], true
}

func computeMidDiff(a, b []string, oldOffset, newOffset int) []diffOp {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	// Bound worst-case Myers work on huge full-file rewrites; the 2 KB diff cap
	// would truncate the output anyway.
	if n+m > 2000 {
		ops := make([]diffOp, 0, n+m)
		for i, line := range a {
			ops = append(ops, diffOp{kind: opDelete, line: line, oldI: oldOffset + i, newI: newOffset})
		}
		for j, line := range b {
			ops = append(ops, diffOp{kind: opInsert, line: line, oldI: oldOffset + n, newI: newOffset + j})
		}
		return ops
	}

	maxD := n + m
	offset := maxD
	v := make([]int, 2*maxD+1)
	trace := make([][]int, 0, maxD+1)

	for d := 0; d <= maxD; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)

		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				return backtrackMyers(a, b, trace, offset, oldOffset, newOffset)
			}
		}
	}
	return nil
}

func backtrackMyers(a, b []string, trace [][]int, offset, oldOffset, newOffset int) []diffOp {
	x, y := len(a), len(b)
	var rev []diffOp

	for d := len(trace) - 1; d > 0; d-- {
		v := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[offset+prevK]
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, diffOp{kind: opEqual, line: a[x], oldI: oldOffset + x, newI: newOffset + y})
		}
		if x == prevX {
			y--
			rev = append(rev, diffOp{kind: opInsert, line: b[y], oldI: oldOffset + x, newI: newOffset + y})
		} else {
			x--
			rev = append(rev, diffOp{kind: opDelete, line: a[x], oldI: oldOffset + x, newI: newOffset + y})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, diffOp{kind: opEqual, line: a[x], oldI: oldOffset + x, newI: newOffset + y})
	}

	slices.Reverse(rev)
	return rev
}

func formatUnifiedHunks(path string, ops []diffOp) []string {
	var changeIndices []int
	for i, op := range ops {
		if op.kind != opEqual {
			changeIndices = append(changeIndices, i)
		}
	}
	if len(changeIndices) == 0 {
		return nil
	}

	type hunkRange struct {
		start int
		end   int
	}
	var hunks []hunkRange
	curStart := max(0, changeIndices[0]-diffContextLines)
	prevChange := changeIndices[0]

	for _, idx := range changeIndices[1:] {
		if idx-prevChange <= 2*diffContextLines+1 {
			prevChange = idx
			continue
		}
		hunks = append(hunks, hunkRange{
			start: curStart,
			end:   min(len(ops), prevChange+diffContextLines+1),
		})
		curStart = max(0, idx-diffContextLines)
		prevChange = idx
	}
	hunks = append(hunks, hunkRange{
		start: curStart,
		end:   min(len(ops), prevChange+diffContextLines+1),
	})

	lines := []string{
		"--- a/" + path,
		"+++ b/" + path,
	}
	for _, h := range hunks {
		slice := ops[h.start:h.end]
		oldStart := slice[0].oldI + 1
		newStart := slice[0].newI + 1
		oldCount, newCount := 0, 0
		for _, op := range slice {
			switch op.kind {
			case opEqual:
				oldCount++
				newCount++
			case opDelete:
				oldCount++
			case opInsert:
				newCount++
			}
		}
		lines = append(lines, fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount))
		for _, op := range slice {
			switch op.kind {
			case opEqual:
				lines = append(lines, " "+op.line)
			case opDelete:
				lines = append(lines, "-"+op.line)
			case opInsert:
				lines = append(lines, "+"+op.line)
			}
		}
	}
	return lines
}

type mismatchCandidate struct {
	startLine int
	endLine   int
	score     int
	exactTrim bool
}

// diagnoseAnchorMismatch runs a bounded read-only trimmed-line scan on 0-match
// anchor edits to report up to 3 candidate line ranges, a concise mismatch
// reason, and a <=512 B excerpt of the best match without mutating disk.
func diagnoseAnchorMismatch(path, normContent, normOld string) error {
	oldLines := strings.Split(strings.TrimSuffix(normOld, "\n"), "\n")
	fileLines := strings.Split(normContent, "\n")

	trimmedOld := make([]string, len(oldLines))
	for i, l := range oldLines {
		trimmedOld[i] = strings.TrimSpace(l)
	}

	candidates := findMismatchCandidates(fileLines, trimmedOld)
	if len(candidates) == 0 {
		return fmt.Errorf("old content not found in %s (reason: no similar lines found)", path)
	}

	best := candidates[0]
	reason := classifyMismatchReason(oldLines, fileLines[best.startLine-1:best.endLine], best.exactTrim)
	excerpt := formatDiagnosticExcerpt(fileLines, best.startLine, best.endLine)

	rangeStrs := make([]string, len(candidates))
	for i, c := range candidates {
		if c.startLine == c.endLine {
			rangeStrs[i] = fmt.Sprintf("line %d", c.startLine)
		} else {
			rangeStrs[i] = fmt.Sprintf("lines %d-%d", c.startLine, c.endLine)
		}
	}

	return fmt.Errorf("old content not found in %s (candidates: %s; reason: %s)\n%s",
		path, strings.Join(rangeStrs, ", "), reason, excerpt)
}

func findMismatchCandidates(fileLines, trimmedOld []string) []mismatchCandidate {
	var all []mismatchCandidate
	if len(trimmedOld) == 1 {
		needle := trimmedOld[0]
		if needle == "" {
			return nil
		}
		lowerNeedle := strings.ToLower(needle)
		for i, line := range fileLines {
			trimmed := strings.TrimSpace(line)
			if trimmed == needle {
				all = append(all, mismatchCandidate{startLine: i + 1, endLine: i + 1, score: 100, exactTrim: true})
			} else if strings.Contains(strings.ToLower(trimmed), lowerNeedle) {
				all = append(all, mismatchCandidate{startLine: i + 1, endLine: i + 1, score: 50})
			}
		}
	} else {
		n := len(trimmedOld)
		minMatched := max(1, (n+1)/2)
		for i := 0; i < len(fileLines); i++ {
			end := min(len(fileLines), i+n)
			matched := 0
			for k := 0; k < end-i; k++ {
				if strings.TrimSpace(fileLines[i+k]) == trimmedOld[k] {
					matched++
				}
			}
			if matched < minMatched {
				continue
			}
			exactTrim := matched == n && end-i == n
			score := matched * 100 / n
			all = append(all, mismatchCandidate{
				startLine: i + 1,
				endLine:   end,
				score:     score,
				exactTrim: exactTrim,
			})
		}
	}

	slices.SortStableFunc(all, func(a, b mismatchCandidate) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return a.startLine - b.startLine
	})

	var top []mismatchCandidate
	for _, c := range all {
		overlaps := false
		for _, kept := range top {
			if c.startLine <= kept.endLine && kept.startLine <= c.endLine {
				overlaps = true
				break
			}
		}
		if overlaps {
			continue
		}
		top = append(top, c)
		if len(top) == 3 {
			break
		}
	}
	return top
}

func classifyMismatchReason(oldLines, candLines []string, exactTrim bool) string {
	if exactTrim {
		hasTabOld, hasSpaceOld := leadingWhitespaceKinds(oldLines)
		hasTabCand, hasSpaceCand := leadingWhitespaceKinds(candLines)
		if (hasTabOld && hasSpaceCand && !hasTabCand) || (hasTabCand && hasSpaceOld && !hasTabOld) {
			return "tabs vs. spaces indentation mismatch"
		}
		return "whitespace or indentation mismatch"
	}
	if len(oldLines) == 1 {
		return "single-line drift"
	}
	return "partial block match (line content drift)"
}

func leadingWhitespaceKinds(lines []string) (hasTab, hasSpace bool) {
	for _, l := range lines {
		for _, r := range l {
			if r == '\t' {
				hasTab = true
			} else if r == ' ' {
				hasSpace = true
			} else {
				break
			}
		}
	}
	return hasTab, hasSpace
}

func formatDiagnosticExcerpt(fileLines []string, startLine, endLine int) string {
	var b strings.Builder
	for i := startLine; i <= endLine; i++ {
		if i > startLine {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "L%d: %s", i, fileLines[i-1])
	}
	s := b.String()
	if len(s) <= config.MaxEditDiagnosticBytes {
		return s
	}
	limit := config.MaxEditDiagnosticBytes - 3
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "..."
}
