package outline

import (
	"strings"
)

type markdownExtractor struct{}

type mdHeading struct {
	level   int
	name    string
	sig     string
	line    int
	nameCol int
}

func (markdownExtractor) Extract(_ string, content []byte) (Result, error) {
	res := Result{
		Language: "markdown",
		Engine:   EngineStructured,
		Symbols:  []Symbol{},
	}
	if len(content) == 0 {
		return res, nil
	}

	lines := strings.Split(string(content), "\n")
	// Trim trailing empty element produced by a final trailing newline.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	totalLines := len(lines)
	if totalLines == 0 {
		return res, nil
	}

	var headings []mdHeading
	var fenceChar byte
	var fenceLen int

	for i := 0; i < totalLines; i++ {
		raw := strings.TrimSuffix(lines[i], "\r")
		trimmed := strings.TrimLeft(raw, " \t")

		if fc, fl, ok := parseFenceOpen(trimmed); ok {
			if fenceChar == 0 {
				fenceChar = fc
				fenceLen = fl
				continue
			}
			if fc == fenceChar && fl >= fenceLen && strings.TrimSpace(trimmed[fl:]) == "" {
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}
		if fenceChar != 0 {
			continue
		}

		// ATX heading: 1..6 '#' followed by space/tab or end of line.
		if level, title, col, ok := parseATXHeading(raw); ok {
			headings = append(headings, mdHeading{
				level:   level,
				name:    title,
				sig:     strings.TrimSpace(raw),
				line:    i + 1,
				nameCol: col,
			})
			continue
		}

		// Setext heading: non-empty line followed by === or --- underline.
		if i+1 < totalLines && strings.TrimSpace(raw) != "" {
			nextRaw := strings.TrimSuffix(lines[i+1], "\r")
			if level, ok := parseSetextUnderline(nextRaw); ok {
				title := strings.TrimSpace(raw)
				leadBytes := len(raw) - len(strings.TrimLeft(raw, " \t"))
				headings = append(headings, mdHeading{
					level:   level,
					name:    title,
					sig:     title,
					line:    i + 1,
					nameCol: utf16Column(raw, leadBytes),
				})
				i++ // skip underline
			}
		}
	}

	// Build hierarchical qualified names and section end lines.
	type stackEntry struct {
		level int
		name  string
	}
	var stack []stackEntry

	for idx, h := range headings {
		for len(stack) > 0 && stack[len(stack)-1].level >= h.level {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, stackEntry{level: h.level, name: h.name})
		qparts := make([]string, len(stack))
		for j, e := range stack {
			qparts[j] = e.name
		}

		endLine := totalLines
		for j := idx + 1; j < len(headings); j++ {
			if headings[j].level <= h.level {
				endLine = headings[j].line - 1
				break
			}
		}
		if endLine < h.line {
			endLine = h.line
		}

		res.Symbols = append(res.Symbols, Symbol{
			Name:          h.name,
			QualifiedName: strings.Join(qparts, " > "),
			Kind:          "heading",
			Signature:     h.sig,
			StartLine:     h.line,
			EndLine:       endLine,
			NameLine:      h.line,
			NameColumn:    h.nameCol,
		})
	}

	return res, nil
}

func parseFenceOpen(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func parseATXHeading(raw string) (level int, title string, nameCol int, ok bool) {
	lead := 0
	for lead < len(raw) && lead < 4 && raw[lead] == ' ' {
		lead++
	}
	if lead == 4 || lead >= len(raw) || raw[lead] != '#' {
		return 0, "", 0, false
	}
	i := lead
	for i < len(raw) && raw[i] == '#' {
		i++
	}
	level = i - lead
	if level < 1 || level > 6 {
		return 0, "", 0, false
	}
	if i < len(raw) && raw[i] != ' ' && raw[i] != '\t' {
		return 0, "", 0, false
	}
	rest := raw[i:]
	ws := 0
	for ws < len(rest) && (rest[ws] == ' ' || rest[ws] == '\t') {
		ws++
	}
	titleStartByte := i + ws
	title = strings.TrimSpace(rest)
	// Strip optional closing #'s preceded by whitespace.
	if trimmed := strings.TrimRight(title, "#"); len(trimmed) < len(title) && (trimmed == "" || strings.HasSuffix(trimmed, " ") || strings.HasSuffix(trimmed, "\t")) {
		title = strings.TrimSpace(trimmed)
	}
	if title == "" {
		return 0, "", 0, false
	}
	return level, title, utf16Column(raw, titleStartByte), true
}

func parseSetextUnderline(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	ch := trimmed[0]
	if ch != '=' && ch != '-' {
		return 0, false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return 0, false
		}
	}
	if ch == '=' {
		return 1, true
	}
	return 2, true
}
