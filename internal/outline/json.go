package outline

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

type jsonExtractor struct{}

func (jsonExtractor) Extract(_ string, content []byte) (Result, error) {
	res := Result{
		Language: "json",
		Engine:   EngineStructured,
		Symbols:  []Symbol{},
	}
	if len(content) == 0 {
		return res, nil
	}

	p := &jsonSpanParser{
		src:  string(content),
		line: 1,
		col:  1,
	}
	p.skipWS()
	if p.pos < len(p.src) {
		if !p.parseValue(nil, &res.Symbols) {
			res.PartialParse = true
		}
		p.skipWS()
		if p.pos < len(p.src) {
			res.PartialParse = true
		}
	}
	return res, nil
}

type jsonSpanParser struct {
	src  string
	pos  int
	line int
	col  int // 1-based UTF-16 column
}

func (p *jsonSpanParser) advanceByte() byte {
	ch := p.src[p.pos]
	p.pos++
	if ch == '\n' {
		p.line++
		p.col = 1
	} else if ch < 0x80 {
		p.col++
	}
	return ch
}

func (p *jsonSpanParser) skipWS() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.advanceByte()
		default:
			return
		}
	}
}

func (p *jsonSpanParser) parseValue(prefix []string, out *[]Symbol) bool {
	p.skipWS()
	if p.pos >= len(p.src) {
		return false
	}
	switch p.src[p.pos] {
	case '{':
		return p.parseObject(prefix, out)
	case '[':
		return p.parseArray(prefix, out)
	case '"':
		_, _, _, ok := p.parseString()
		return ok
	case 't':
		return p.expectLiteral("true")
	case 'f':
		return p.expectLiteral("false")
	case 'n':
		return p.expectLiteral("null")
	default:
		return p.parseNumber()
	}
}

func (p *jsonSpanParser) parseObject(prefix []string, out *[]Symbol) bool {
	p.advanceByte() // '{'
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == '}' {
		p.advanceByte()
		return true
	}

	for p.pos < len(p.src) {
		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != '"' {
			return false
		}
		keyStartLine := p.line
		keyNameLine := p.line
		keyNameCol := p.col + 1 // column of first character inside quotes
		key, ok := p.readStringValue()
		if !ok {
			return false
		}

		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != ':' {
			return false
		}
		p.advanceByte() // ':'

		qparts := make([]string, len(prefix)+1)
		copy(qparts, prefix)
		qparts[len(prefix)] = key

		idx := len(*out)
		*out = append(*out, Symbol{
			Name:          key,
			QualifiedName: strings.Join(qparts, "."),
			Kind:          "property",
			StartLine:     keyStartLine,
			EndLine:       keyStartLine,
			NameLine:      keyNameLine,
			NameColumn:    keyNameCol,
		})

		if !p.parseValue(qparts, out) {
			(*out)[idx].EndLine = p.line
			return false
		}
		(*out)[idx].EndLine = p.line

		p.skipWS()
		if p.pos >= len(p.src) {
			return false
		}
		if p.src[p.pos] == ',' {
			p.advanceByte()
			continue
		}
		if p.src[p.pos] == '}' {
			p.advanceByte()
			return true
		}
		return false
	}
	return false
}

func (p *jsonSpanParser) parseArray(prefix []string, out *[]Symbol) bool {
	p.advanceByte() // '['
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == ']' {
		p.advanceByte()
		return true
	}
	for p.pos < len(p.src) {
		if !p.parseValue(prefix, out) {
			return false
		}
		p.skipWS()
		if p.pos >= len(p.src) {
			return false
		}
		if p.src[p.pos] == ',' {
			p.advanceByte()
			continue
		}
		if p.src[p.pos] == ']' {
			p.advanceByte()
			return true
		}
		return false
	}
	return false
}

func (p *jsonSpanParser) readStringValue() (string, bool) {
	raw, _, _, ok := p.parseString()
	if !ok {
		return "", false
	}
	unquoted, err := strconv.Unquote(raw)
	if err != nil {
		return raw[1 : len(raw)-1], true
	}
	return unquoted, true
}

func (p *jsonSpanParser) parseString() (raw string, startLine, startCol int, ok bool) {
	startPos := p.pos
	startLine = p.line
	startCol = p.col
	p.advanceByte() // opening '"'

	for p.pos < len(p.src) {
		b := p.src[p.pos]
		if b == '"' {
			p.advanceByte()
			return p.src[startPos:p.pos], startLine, startCol, true
		}
		if b == '\\' {
			p.advanceByte()
			if p.pos >= len(p.src) {
				return "", startLine, startCol, false
			}
			p.advanceRune()
			continue
		}
		if b < 0x20 {
			return "", startLine, startCol, false
		}
		p.advanceRune()
	}
	return "", startLine, startCol, false
}

func (p *jsonSpanParser) advanceRune() {
	if p.src[p.pos] < 0x80 {
		p.advanceByte()
		return
	}
	for _, r := range p.src[p.pos:] {
		size := len(string(r))
		p.pos += size
		p.col += utf16.RuneLen(r)
		return
	}
}

func (p *jsonSpanParser) expectLiteral(lit string) bool {
	if !strings.HasPrefix(p.src[p.pos:], lit) {
		return false
	}
	for i := 0; i < len(lit); i++ {
		p.advanceByte()
	}
	return true
}

func (p *jsonSpanParser) parseNumber() bool {
	start := p.pos
	if p.pos < len(p.src) && p.src[p.pos] == '-' {
		p.advanceByte()
	}
	digits := 0
	for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
		p.advanceByte()
		digits++
	}
	if digits == 0 {
		return false
	}
	if p.pos < len(p.src) && p.src[p.pos] == '.' {
		p.advanceByte()
		frac := 0
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.advanceByte()
			frac++
		}
		if frac == 0 {
			return false
		}
	}
	if p.pos < len(p.src) && (p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
		p.advanceByte()
		if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
			p.advanceByte()
		}
		exp := 0
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.advanceByte()
			exp++
		}
		if exp == 0 {
			return false
		}
	}
	return p.pos > start
}
