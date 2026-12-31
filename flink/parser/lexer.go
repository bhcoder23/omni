package parser

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type token struct {
	text, keyword string
	kind          byte
	Loc
}

// Keywords and punctuation use their spelling. A quoted name never
// participates in keyword matching.
func (t token) key() string { return t.keyword }

func lex(sql string) ([]token, error) {
	var out []token
	for i := 0; i < len(sql); {
		start := i
		r, n := utf8.DecodeRuneInString(sql[i:])
		i += n
		kind := byte('p')
		switch {
		case unicode.IsSpace(r):
			continue
		case r == '-' && i < len(sql) && sql[i] == '-':
			for i < len(sql) && sql[i] != '\n' && sql[i] != '\r' {
				i++
			}
			continue
		case r == '/' && i < len(sql) && sql[i] == '*':
			i++
			end := strings.Index(sql[i:], "*/")
			if end < 0 {
				return out, &ParseError{"unterminated comment", start}
			}
			hint := i < len(sql) && sql[i] == '+'
			i += end + 2
			if !hint {
				continue
			}
			kind = 'h'
		case r == '\'' || r == '`':
			kind = 'q'
			if r == '\'' {
				kind = 's'
			}
			for {
				if i == len(sql) {
					return out, &ParseError{"unterminated quoted token", start}
				}
				i++
				if sql[i-1] != byte(r) {
					continue
				}
				if i == len(sql) || sql[i] != byte(r) {
					break
				}
				i++
			}
		case unicode.IsLetter(r) || r == '_' || r == '$':
			kind = 'w'
			for i < len(sql) {
				c, size := utf8.DecodeRuneInString(sql[i:])
				if !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '_' && c != '$' {
					break
				}
				i += size
			}
		case r >= '0' && r <= '9' || r == '.' && i < len(sql) && sql[i] >= '0' && sql[i] <= '9':
			kind = 'n'
			for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
				i++
			}
			if r != '.' && i < len(sql) && sql[i] == '.' {
				i++
				for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
					i++
				}
			}
			if i < len(sql) && (sql[i] == 'e' || sql[i] == 'E') {
				j := i + 1
				if j < len(sql) && (sql[j] == '+' || sql[j] == '-') {
					j++
				}
				if j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
					i = j + 1
					for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
						i++
					}
				}
			}
		default:
			if i < len(sql) {
				switch sql[start : i+1] {
				case "<=", ">=", "<>", "!=", "||", "=>":
					i++
				}
			}
		}
		t := token{text: sql[start:i], kind: kind, Loc: Loc{start, i}}
		switch kind {
		case 'w':
			t.keyword = strings.ToUpper(t.text)
		case 'p':
			t.keyword = t.text
		}
		out = append(out, t)
	}
	return out, nil
}

type Segment struct {
	Text               string
	ByteStart, ByteEnd int
}

func (s Segment) Empty() bool {
	toks, err := lex(s.Text)
	return err == nil && empty(toks)
}

func empty(toks []token) bool {
	for _, t := range toks {
		if t.text != ";" {
			return false
		}
	}
	return true
}

// Split keeps RichSqlInsert delimiters inside SqlStatementSet. END in
// a CASE expression cannot follow an insert delimiter in a valid set.
func Split(script string) []Segment {
	var segments []Segment
	scanSegments(script, func(seg Segment, _ []token, _ error) bool {
		segments = append(segments, seg)
		return true
	})
	return segments
}

// scanSegments owns the tokens. A visitor can consume a segment in place.
// An unterminated token leaves the tail intact for diagnostics.
func scanSegments(script string, visit func(Segment, []token, error) bool) {
	toks, err := lex(script)
	start, first := 0, 0
	inSet := false
	for i, t := range toks {
		if t.key() == "STATEMENT" && i+2 < len(toks) && toks[i+1].key() == "SET" && toks[i+2].key() == "BEGIN" {
			head := toks[first].key()
			inSet = head == "EXECUTE" || head == "EXPLAIN"
		}
		if inSet && i > first && t.key() == "END" && toks[i-1].text == ";" {
			inSet = false
		}
		if t.text == ";" && !inSet {
			if !visit(Segment{script[start:t.End], start, t.End}, toks[first:i+1:i+1], nil) {
				return
			}
			start, first = t.End, i+1
		}
	}
	if err != nil || start < len(script) {
		visit(Segment{script[start:], start, len(script)}, toks[first:], err)
	}
}

// TableHints and select hints contain comma-separated named calls.
func (p *parser) hint() error {
	hint := p.cur()
	tokens, err := lex(hint.text[3 : len(hint.text)-2])
	if err != nil {
		return p.err("invalid hint")
	}
	h := parser{toks: append(tokens, token{})}
	for {
		if h.cur().kind != 'w' {
			return p.err("expected hint name")
		}
		h.i++
		if h.match("(") && !h.match(")") {
			for {
				if !h.hintValue() {
					return p.err("expected hint argument")
				}
				if h.match("=") && !h.hintValue() {
					return p.err("expected hint value")
				}
				if !h.match(",") {
					break
				}
			}
			if !h.match(")") {
				return p.err("expected ')' in hint")
			}
		}
		if !h.match(",") {
			break
		}
	}
	if h.cur().kind != 0 {
		return p.err("unexpected token in hint")
	}
	p.i++
	return nil
}

func (p *parser) hintValue() bool {
	switch p.cur().kind {
	case 's', 'q', 'w', 'n':
		p.i++
		return true
	}
	return false
}
