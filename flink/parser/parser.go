// Package parser parses a subset of Flink 1.20 SQL for dependency analysis.
// Grammar: flink-sql-parser/src/main/codegen/{templates/Parser.jj,includes/parserImpls.ftl}.
package parser

import (
	_ "embed"
	"fmt"
	"strings"
)

type Loc struct{ Start, End int }

func (l Loc) GetLoc() Loc { return l }

type ParseError struct {
	Message  string
	Position int
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("syntax error at byte %d: %s", e.Position, e.Message)
}

type NameRef struct {
	Loc
	Parts     []string
	Write     bool
	Overwrite bool   // INSERT OVERWRITE on this sink only
	Alias     string // direct alias of this relation occurrence
}

type Statement struct {
	MergeActions []string // one action per WHEN, in source order
	Temporary    bool     // explicit TEMPORARY declaration or DROP
	Loc
	Kind   string
	Object []string // object addressed by a catalog or session command
	Names  []NameRef
	// Inserts keeps each sink paired with its own sources.
	Inserts []Statement
}

type ParseResult struct{ Statements []Statement }

type parser struct {
	toks     []token
	i, depth int
	names    []NameRef
	scope    map[string]int
	inBound  bool
}

func (p *parser) cur() token { return p.toks[p.i] }

func (p *parser) next() token {
	if p.cur().kind == 0 {
		return p.cur()
	}
	return p.toks[p.i+1]
}

func (p *parser) end() int { return p.toks[p.i-1].End }

func (p *parser) match(keys ...string) bool {
	k := p.cur().key()
	for _, s := range keys {
		if k == s {
			p.i++
			return true
		}
	}
	return false
}

func (p *parser) err(msg string) error { return &ParseError{msg, p.cur().Start} }

func (p *parser) expect(s string) error {
	if !p.match(s) {
		return p.err("expected " + s)
	}
	return nil
}

const maxNestingDepth = 10000

func (p *parser) enterNesting() error {
	if p.depth >= maxNestingDepth {
		return p.err("statement is nested too deeply")
	}
	p.depth++
	return nil
}

func (p *parser) leaveNesting() { p.depth-- }

// FlinkSqlParserImpl.getMetadata().isReservedWord, verified by
// testdata/dialects/check.sh against the 1.20.1 planner.
//
//go:embed reserved.txt
var reservedWords string

var reserved = func() map[string]bool {
	words := make(map[string]bool)
	for _, word := range strings.Fields(reservedWords) {
		words[word] = true
	}
	return words
}()

func (t token) identifier() bool {
	return t.kind == 'q' && len(t.text) > 2 || t.kind == 'w' && !reserved[t.key()]
}

func (p *parser) ident() (string, error) {
	t := p.cur()
	if !t.identifier() {
		return "", p.err("expected identifier")
	}
	p.i++
	if t.kind == 'q' {
		return strings.ReplaceAll(t.text[1:len(t.text)-1], "``", "`"), nil
	}
	return t.text, nil
}

func (p *parser) path() ([]string, error) {
	var parts []string
	for {
		v, err := p.ident()
		if err != nil {
			return nil, err
		}
		parts = append(parts, v)
		if !p.match(".") {
			break
		}
	}
	return parts, nil
}

func (p *parser) name(write bool) error {
	start := p.cur().Start
	parts, err := p.path()
	if err != nil {
		return err
	}
	if write || len(parts) > 1 || p.scope[parts[0]] == 0 {
		p.names = append(p.names, NameRef{Loc: Loc{start, p.end()}, Parts: parts, Write: write})
	}
	return nil
}

func (p *parser) columns() error {
	if err := p.expect("("); err != nil {
		return err
	}
	for {
		if _, err := p.ident(); err != nil {
			return err
		}
		if !p.match(",") {
			break
		}
	}
	return p.expect(")")
}

func Parse(sql string) (*ParseResult, error) {
	toks, err := lex(sql)
	if err != nil {
		return nil, err
	}
	return parseTokens(toks, len(sql))
}

func parseTokens(toks []token, end int) (*ParseResult, error) {
	p := parser{toks: append(toks, token{Loc: Loc{end, end}}), scope: map[string]int{}}
	var r ParseResult
	for p.cur().kind != 0 {
		if p.match(";") {
			continue
		}
		stmt, err := p.statement()
		if err != nil {
			return nil, err
		}
		if p.cur().kind != 0 && !p.match(";") {
			return nil, p.err("unexpected token after statement")
		}
		r.Statements = append(r.Statements, stmt)
	}
	if len(r.Statements) == 0 {
		return nil, p.err("expected statement")
	}
	return &r, nil
}

// SqlExecute and SqlStatementSet require at least one terminated insert.
func (p *parser) statement() (Statement, error) {
	p.names = nil
	s := Statement{Loc: Loc{Start: p.cur().Start}}
	explain := p.match("EXPLAIN")
	if explain {
		if err := p.explainOptions(); err != nil {
			return s, err
		}
	}
	wrapped := explain || p.match("EXECUTE")
	var err error
	switch {
	case wrapped && p.match("STATEMENT"):
		s.Kind = "STATEMENT_SET"
		if err = p.expect("SET"); err != nil {
			return s, err
		}
		if err = p.expect("BEGIN"); err != nil {
			return s, err
		}
		for {
			child := Statement{Kind: "INSERT", Loc: Loc{Start: p.cur().Start}}
			first := len(p.names)
			if err = p.insert(); err != nil {
				return s, err
			}
			child.End = p.end()
			child.Names = p.names[first:len(p.names):len(p.names)]
			s.Inserts = append(s.Inserts, child)
			if err = p.expect(";"); err != nil {
				return s, err
			}
			if p.match("END") {
				break
			}
		}
	case p.cur().key() == "INSERT" || p.cur().key() == "UPSERT":
		s.Kind = "INSERT"
		err = p.insert()
	case !wrapped && p.isCommand():
		err = p.command(&s)
	case !wrapped && p.match("REPLACE"):
		s.Kind = "REPLACE_TABLE"
		if err = p.expect("TABLE"); err == nil {
			err = p.createTable(true)
		}
	case !wrapped && p.match("CREATE"):
		s.Kind, err = p.create(&s)
	default:
		s.Kind = "QUERY"
		err = p.query()
	}
	if err != nil {
		return s, err
	}
	if explain {
		s.Kind = "EXPLAIN"
	}
	s.End = p.end()
	s.Names = p.names
	return s, nil
}

func (p *parser) insert() error {
	upsert := p.match("UPSERT")
	if !upsert && !p.match("INSERT") {
		return p.err("expected INSERT or UPSERT")
	}
	overwrite := !p.match("INTO")
	if overwrite && (upsert || !p.match("OVERWRITE")) {
		return p.err("expected INTO or INSERT OVERWRITE")
	}
	if err := p.name(true); err != nil {
		return err
	}
	p.names[len(p.names)-1].Overwrite = overwrite
	if p.cur().kind == 'h' {
		if err := p.hint(); err != nil {
			return err
		}
	}
	if p.match("PARTITION") {
		if err := p.properties(false); err != nil {
			return err
		}
	}
	if p.cur().text == "(" && p.next().identifier() {
		if err := p.insertColumns(); err != nil {
			return err
		}
	}
	return p.query()
}

// RichSqlInsert accepts compound names or an extended table declaration.
func (p *parser) insertColumns() error {
	p.i++
	typed := false
	for first := true; ; first = false {
		if _, err := p.path(); err != nil {
			return err
		}
		if first {
			typed = p.cur().text != "," && p.cur().text != ")"
		}
		if typed {
			if p.cur().identifier() {
				if _, err := p.path(); err != nil {
					return err
				}
			} else if err := p.extendedType(); err != nil {
				return err
			}
		}
		if !p.match(",") {
			return p.expect(")")
		}
	}
}

func (p *parser) words(keys ...string) error {
	for _, key := range keys {
		if err := p.expect(key); err != nil {
			return err
		}
	}
	return nil
}

// Statements visits non-empty segments in order. Nodes have segment-relative
// spans and errors have script-relative offsets. Returning false stops parsing.
func Statements(script string, visit func(Segment, *Statement, error) bool) {
	scanSegments(script, func(seg Segment, toks []token, err error) bool {
		if err != nil {
			return visit(seg, nil, err)
		}
		if empty(toks) {
			return true
		}
		// Reuse the terminator slot for EOF. No append can overwrite the next segment.
		end := len(seg.Text)
		if toks[len(toks)-1].text == ";" {
			toks = toks[:len(toks)-1]
			end--
		}
		if seg.ByteStart != 0 {
			for j := range toks {
				toks[j].Start -= seg.ByteStart
				toks[j].End -= seg.ByteStart
			}
		}
		r, err := parseTokens(toks, end)
		if err != nil {
			if pe, ok := err.(*ParseError); ok {
				pe.Position += seg.ByteStart
			}
			return visit(seg, nil, err)
		}
		if len(r.Statements) != 1 {
			return visit(seg, nil, &ParseError{"expected one statement", seg.ByteStart})
		}
		return visit(seg, &r.Statements[0], nil)
	})
}
