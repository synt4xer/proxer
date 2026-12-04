package outline

import (
	"regexp"
	"strings"
)

type heuristicExtractor struct {
	language string
}

var (
	// Explicit keyword declarations: [modifiers...] <kw> <name>
	reKeywordDecl = regexp.MustCompile(`^\s*(?:(?:pub(?:\s*\([^)]*\))?|public|private|protected|internal|static|abstract|override|final|sealed|virtual|inline|constexpr|extern|export|default|async|suspend|unsafe|const|readonly|open|data)\s+)*(func|function|fn|def|defp|defmacro|defmodule|fun|sub|proc|class|struct|interface|trait|protocol|enum|union|record|type|typedef|object|module|namespace|impl)\b\s+(?:[A-Za-z_][A-Za-z0-9_:<>]*\s+for\s+)?([A-Za-z_][A-Za-z0-9_]*)(.*)`)

	// JS/TS const/let/var arrow or function expression: export const Foo = (...) => or function
	reJSConstFunc = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*(?:async\s+)?(?:function\b|\([^)]*\)\s*=>|[A-Za-z_$][A-Za-z0-9_$]*\s*=>)`)

	// SQL CREATE statements
	reSQLCreate = regexp.MustCompile(`(?i)^\s*CREATE\s+(?:OR\s+REPLACE\s+)?(?:TEMP(?:ORARY)?\s+)?(TABLE|VIEW|INDEX|FUNCTION|PROCEDURE|TRIGGER|TYPE)\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:[A-Za-z_"][A-Za-z0-9_"]*\.)?"?([A-Za-z_][A-Za-z0-9_]*)"?`)

	// HCL blocks: resource "aws_s3_bucket" "name" {
	reHCLBlock = regexp.MustCompile(`^\s*(resource|data|module|variable|output|provider|locals)\b`)

	// C-family / Java / C# / TS / PHP method or function signature without keyword:
	// e.g. "public String getName(int id) {" or "void AuthService::login() {"
	reMethodLike = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|abstract|override|final|sealed|virtual|inline|constexpr|extern|async|readonly|get|set)\s+)*(?:[A-Za-z_~][A-Za-z0-9_:<>\[\]\*&\s]*\s+)?(?:[A-Za-z_][A-Za-z0-9_]*::)?([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*(?:const\s*)?(?:throws\s+[A-Za-z0-9_,\s]+)?(?::\s*[^{;=]+)?(?:\{.*)?\s*$`)

	// Bash function: name() {
	reShellFunc = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*\)\s*\{`)

	reHCLName = regexp.MustCompile(`"([^"]+)"`)
)

var nonMethodKeywords = map[string]bool{
	"if": true, "else": true, "for": true, "while": true, "switch": true,
	"case": true, "catch": true, "return": true, "sizeof": true, "typeof": true,
	"delete": true, "throw": true, "new": true, "do": true, "try": true,
	"with": true, "match": true, "select": true, "when": true,
}

var containerKinds = map[string]bool{
	"class": true, "struct": true, "interface": true, "trait": true,
	"protocol": true, "enum": true, "impl": true, "module": true,
	"defmodule": true, "namespace": true, "object": true, "record": true,
}

type scopeEntry struct {
	symIdx     int
	kind       string
	name       string
	openDepth  int
	indent     int
	needBrace  bool
	isEndBlock bool
	isSQL      bool
	inDollar   bool
}

func (h heuristicExtractor) Extract(_ string, content []byte) (Result, error) {
	res := Result{
		Language:    h.language,
		Engine:      EngineHeuristic,
		Approximate: true,
		Symbols:     []Symbol{},
	}
	if len(content) == 0 {
		return res, nil
	}

	rawLines := strings.Split(string(content), "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	totalLines := len(rawLines)
	if totalLines == 0 {
		return res, nil
	}

	maskedLines := maskCommentsAndStrings(rawLines, h.language)
	indentBased := isIndentOutlineLang(h.language)
	endBased := isEndBlockLang(h.language)
	isSQL := h.language == "sql"

	braceDepth := 0
	var stack []scopeEntry

	closeScope := func(entry scopeEntry, endLine int) {
		if endLine < res.Symbols[entry.symIdx].StartLine {
			endLine = res.Symbols[entry.symIdx].StartLine
		}
		res.Symbols[entry.symIdx].EndLine = endLine
	}

	lastNonBlankLine := 0
	for i := 0; i < totalLines; i++ {
		lineNum := i + 1
		raw := strings.TrimSuffix(rawLines[i], "\r")
		masked := maskedLines[i]
		trimmed := strings.TrimSpace(masked)

		if trimmed != "" {
			lastNonBlankLine = lineNum
		}

		// Close indentation-based scopes when indentation drops.
		if indentBased && trimmed != "" {
			curIndent := leadingIndent(raw)
			for len(stack) > 0 {
				top := stack[len(stack)-1]
				if curIndent <= top.indent {
					end := lastNonBlankLine - 1
					if end < res.Symbols[top.symIdx].StartLine {
						end = res.Symbols[top.symIdx].StartLine
					}
					closeScope(top, end)
					stack = stack[:len(stack)-1]
				} else {
					break
				}
			}
		}

		// Check SQL termination.
		if isSQL && len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.isSQL {
				if strings.Contains(raw, "$$") {
					top.inDollar = !top.inDollar
				}
				if !top.inDollar && strings.Contains(masked, ";") {
					closeScope(*top, lineNum)
					stack = stack[:len(stack)-1]
				}
			}
		}

		// Try matching a new declaration on this line.
		if sym, isContainer, ok := h.matchLine(raw, masked, lineNum, stack); ok {
			symIdx := len(res.Symbols)
			res.Symbols = append(res.Symbols, sym)

			if isSQL {
				entry := scopeEntry{
					symIdx: symIdx,
					kind:   sym.Kind,
					name:   sym.Name,
					isSQL:  true,
				}
				if strings.Contains(raw, "$$") {
					entry.inDollar = strings.Count(raw, "$$")%2 == 1
				}
				if !entry.inDollar && strings.Contains(masked, ";") {
					res.Symbols[symIdx].EndLine = lineNum
				} else {
					stack = append(stack, entry)
				}
			} else if indentBased {
				stack = append(stack, scopeEntry{
					symIdx: symIdx,
					kind:   sym.Kind,
					name:   sym.Name,
					indent: leadingIndent(raw),
				})
			} else if endBased {
				if !isSingleLineEnd(masked) {
					stack = append(stack, scopeEntry{
						symIdx:     symIdx,
						kind:       sym.Kind,
						name:       sym.Name,
						isEndBlock: true,
					})
				}
			} else {
				_ = isContainer
				openBraces := strings.Count(masked, "{")
				closeBraces := strings.Count(masked, "}")
				if openBraces > 0 {
					if openBraces == closeBraces {
						// Single-line { ... } declaration.
						res.Symbols[symIdx].EndLine = lineNum
					} else {
						stack = append(stack, scopeEntry{
							symIdx:    symIdx,
							kind:      sym.Kind,
							name:      sym.Name,
							openDepth: braceDepth + 1,
						})
					}
				} else if !strings.Contains(masked, ";") {
					// Allman style: opening '{' may appear on the next line.
					stack = append(stack, scopeEntry{
						symIdx:    symIdx,
						kind:      sym.Kind,
						name:      sym.Name,
						openDepth: braceDepth + 1,
						needBrace: true,
					})
				}
			}
		}

		// Update brace depth and close brace-delimited scopes.
		if !indentBased && !endBased && !isSQL {
			for j := 0; j < len(masked); j++ {
				switch masked[j] {
				case '{':
					braceDepth++
					for k := len(stack) - 1; k >= 0; k-- {
						if stack[k].needBrace {
							stack[k].needBrace = false
							stack[k].openDepth = braceDepth
							break
						}
					}
				case '}':
					for len(stack) > 0 && !stack[len(stack)-1].needBrace && braceDepth <= stack[len(stack)-1].openDepth {
						top := stack[len(stack)-1]
						closeScope(top, lineNum)
						stack = stack[:len(stack)-1]
					}
					if braceDepth > 0 {
						braceDepth--
					}
				}
			}
		} else if endBased {
			// Close 'end'-delimited scopes (skip if declaration was on this same line and already handled).
			if trimmed == "end" || strings.HasPrefix(trimmed, "end ") || strings.HasPrefix(trimmed, "end;") {
				if len(stack) > 0 && stack[len(stack)-1].isEndBlock {
					top := stack[len(stack)-1]
					closeScope(top, lineNum)
					stack = stack[:len(stack)-1]
				}
			}
		}
	}

	// Close any unclosed scopes at EOF.
	for _, entry := range stack {
		closeScope(entry, totalLines)
	}

	return res, nil
}

func (h heuristicExtractor) matchLine(raw, masked string, lineNum int, stack []scopeEntry) (Symbol, bool, bool) {
	if strings.TrimSpace(masked) == "" {
		return Symbol{}, false, false
	}

	// HCL blocks (Terraform): resource "type" "name" {
	if h.language == "hcl" {
		if m := reHCLBlock.FindStringSubmatch(masked); m != nil {
			blockKind := m[1]
			names := reHCLName.FindAllStringSubmatchIndex(raw, 2)
			name := blockKind
			nameCol := utf16Column(raw, strings.Index(raw, blockKind))
			if len(names) > 0 {
				last := names[len(names)-1]
				name = raw[last[2]:last[3]]
				nameCol = utf16Column(raw, last[2])
			}
			return Symbol{
				Name:          name,
				QualifiedName: name,
				Kind:          blockKind,
				Signature:     strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "{")),
				StartLine:     lineNum,
				EndLine:       lineNum,
				NameLine:      lineNum,
				NameColumn:    nameCol,
			}, false, true
		}
	}

	// SQL CREATE statements.
	if h.language == "sql" {
		if idx := reSQLCreate.FindStringSubmatchIndex(masked); idx != nil {
			kind := strings.ToLower(masked[idx[2]:idx[3]])
			name := raw[idx[4]:idx[5]]
			return Symbol{
				Name:          name,
				QualifiedName: name,
				Kind:          kind,
				Signature:     strings.TrimSpace(raw),
				StartLine:     lineNum,
				EndLine:       lineNum,
				NameLine:      lineNum,
				NameColumn:    utf16Column(raw, idx[4]),
			}, false, true
		}
		return Symbol{}, false, false
	}

	// Shell function: foo() {
	if h.language == "shell" {
		if idx := reShellFunc.FindStringSubmatchIndex(masked); idx != nil {
			name := raw[idx[2]:idx[3]]
			return Symbol{
				Name:          name,
				QualifiedName: name,
				Kind:          "function",
				Signature:     name + "()",
				StartLine:     lineNum,
				EndLine:       lineNum,
				NameLine:      lineNum,
				NameColumn:    utf16Column(raw, idx[2]),
			}, false, true
		}
	}

	// Keyword declarations: func, fn, def, class, struct, interface, trait, impl, etc.
	if idx := reKeywordDecl.FindStringSubmatchIndex(masked); idx != nil {
		kw := masked[idx[2]:idx[3]]
		name := raw[idx[4]:idx[5]]
		tail := strings.TrimSpace(masked[idx[6]:idx[7]])
		// Ignore forward/variable declarations like `type Foo;` or `struct Foo *p;` unless it's a definition.
		if kw == "type" && strings.HasPrefix(tail, "(") {
			return Symbol{}, false, false
		}
		// Ignore Ruby/Elixir/Python false positives where `def` is not followed by identifier.
		kind := normalizeSymbolKind(kw)
		isContainer := containerKinds[kw]
		qname := qualifyWithStack(name, stack)
		if isContainer {
			qname = qualifyContainer(name, stack)
		}
		return Symbol{
			Name:          name,
			QualifiedName: qname,
			Kind:          kind,
			Signature:     cleanSignature(raw),
			StartLine:     lineNum,
			EndLine:       lineNum,
			NameLine:      lineNum,
			NameColumn:    utf16Column(raw, idx[4]),
		}, isContainer, true
	}

	// JS/TS const arrow / function expression.
	if h.language == "javascript" || h.language == "typescript" {
		if idx := reJSConstFunc.FindStringSubmatchIndex(masked); idx != nil {
			name := raw[idx[2]:idx[3]]
			return Symbol{
				Name:          name,
				QualifiedName: qualifyWithStack(name, stack),
				Kind:          "function",
				Signature:     cleanSignature(raw),
				StartLine:     lineNum,
				EndLine:       lineNum,
				NameLine:      lineNum,
				NameColumn:    utf16Column(raw, idx[2]),
			}, false, true
		}
	}

	// C-family / Java / C# / TS / PHP method or function without a `func`/`def` keyword.
	if !isIndentOutlineLang(h.language) && !isEndBlockLang(h.language) {
		if idx := reMethodLike.FindStringSubmatchIndex(masked); idx != nil {
			name := raw[idx[2]:idx[3]]
			if !nonMethodKeywords[name] && (strings.Contains(masked, "{") || len(stack) > 0) {
				kind := "function"
				if len(stack) > 0 {
					kind = "method"
				}
				return Symbol{
					Name:          name,
					QualifiedName: qualifyWithStack(name, stack),
					Kind:          kind,
					Signature:     cleanSignature(raw),
					StartLine:     lineNum,
					EndLine:       lineNum,
					NameLine:      lineNum,
					NameColumn:    utf16Column(raw, idx[2]),
				}, false, true
			}
		}
	}

	return Symbol{}, false, false
}

func qualifyWithStack(name string, stack []scopeEntry) string {
	var parts []string
	for _, s := range stack {
		if containerKinds[s.kind] || s.kind == "class" || s.kind == "struct" || s.kind == "impl" || s.kind == "module" || s.kind == "interface" || s.kind == "trait" || s.kind == "namespace" {
			parts = append(parts, s.name)
		}
	}
	if len(parts) == 0 {
		return name
	}
	return strings.Join(parts, ".") + "." + name
}

func qualifyContainer(name string, stack []scopeEntry) string {
	return qualifyWithStack(name, stack)
}

func normalizeSymbolKind(kw string) string {
	switch kw {
	case "func", "function", "fn", "def", "defp", "fun", "sub", "proc":
		return "function"
	case "defmodule", "module":
		return "module"
	default:
		return kw
	}
}

func cleanSignature(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, "{")
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:197] + "..."
	}
	return s
}

func leadingIndent(raw string) int {
	n := 0
	for _, r := range raw {
		if r == ' ' {
			n++
		} else if r == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func isIndentOutlineLang(lang string) bool {
	switch lang {
	case "python", "nim", "haskell", "fsharp", "mojo", "coffeescript", "yaml":
		return true
	default:
		return false
	}
}

func isEndBlockLang(lang string) bool {
	switch lang {
	case "ruby", "elixir", "lua":
		return true
	default:
		return false
	}
}

func isSingleLineEnd(masked string) bool {
	fields := strings.Fields(masked)
	return len(fields) > 1 && fields[len(fields)-1] == "end"
}

// maskCommentsAndStrings replaces string literals and comments with spaces while
// preserving byte lengths and offsets on each line.
func maskCommentsAndStrings(rawLines []string, lang string) []string {
	out := make([]string, len(rawLines))
	inBlockComment := false
	var tripleQuote string

	hashComments := lang == "python" || lang == "ruby" || lang == "shell" || lang == "elixir" ||
		lang == "yaml" || lang == "toml" || lang == "hcl" || lang == "perl" || lang == "r" ||
		lang == "julia" || lang == "nim" || lang == "crystal"
	dashComments := lang == "sql" || lang == "lua" || lang == "haskell" || lang == "elm"

	for idx, raw := range rawLines {
		line := strings.TrimSuffix(raw, "\r")
		buf := []byte(line)
		n := len(buf)
		i := 0
		for i < n {
			if tripleQuote != "" {
				if strings.HasPrefix(line[i:], tripleQuote) {
					for k := 0; k < 3; k++ {
						buf[i+k] = ' '
					}
					i += 3
					tripleQuote = ""
					continue
				}
				buf[i] = ' '
				i++
				continue
			}

			if inBlockComment {
				if i+1 < n && line[i] == '*' && line[i+1] == '/' {
					buf[i], buf[i+1] = ' ', ' '
					i += 2
					inBlockComment = false
					continue
				}
				buf[i] = ' '
				i++
				continue
			}

			// Triple-quoted strings (Python/Elixir/Mojo).
			if (lang == "python" || lang == "elixir" || lang == "mojo") &&
				(strings.HasPrefix(line[i:], `"""`) || strings.HasPrefix(line[i:], `'''`)) {
				tripleQuote = line[i : i+3]
				for k := 0; k < 3; k++ {
					buf[i+k] = ' '
				}
				i += 3
				continue
			}

			// Line comments.
			if i+1 < n && line[i] == '/' && line[i+1] == '/' {
				for j := i; j < n; j++ {
					buf[j] = ' '
				}
				break
			}
			if hashComments && line[i] == '#' {
				for j := i; j < n; j++ {
					buf[j] = ' '
				}
				break
			}
			if dashComments && i+1 < n && line[i] == '-' && line[i+1] == '-' {
				for j := i; j < n; j++ {
					buf[j] = ' '
				}
				break
			}

			// Block comments /* ... */.
			if i+1 < n && line[i] == '/' && line[i+1] == '*' {
				buf[i], buf[i+1] = ' ', ' '
				i += 2
				inBlockComment = true
				continue
			}

			// Single-line string literals ("...", '...', `...`).
			if line[i] == '"' || line[i] == '\'' || line[i] == '`' {
				quote := line[i]
				buf[i] = ' '
				i++
				for i < n {
					if line[i] == '\\' && quote != '`' {
						buf[i] = ' '
						i++
						if i < n {
							buf[i] = ' '
							i++
						}
						continue
					}
					ch := line[i]
					buf[i] = ' '
					i++
					if ch == quote {
						break
					}
				}
				continue
			}

			i++
		}
		out[idx] = string(buf)
	}
	return out
}
