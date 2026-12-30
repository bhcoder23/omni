package parser

import (
	"errors"
)

// The words and small clauses that the statements of the Databricks SQL
// reference share. A word the lexer has no keyword token for is matched by
// its text, so a quoted name never reads as one.

// atWords reports whether the coming tokens are these words, in upper case.
func (p *Parser) atWords(words ...string) bool {
	for i, w := range words {
		if !isWord(p.peek(i), w) {
			return false
		}
	}
	return true
}

// matchWords consumes these words when they come next, all or none.
func (p *Parser) matchWords(words ...string) bool {
	if !p.atWords(words...) {
		return false
	}
	for range words {
		p.advance()
	}
	return true
}

func (p *Parser) expectWords(words ...string) error {
	for _, w := range words {
		if !p.matchWords(w) {
			return p.errorf("expected %s, got %q", w, p.cur().Text)
		}
	}
	return nil
}

// clauseSet refuses a clause written twice, as the workspace does with
// DUPLICATE_CLAUSES.
type clauseSet map[string]bool

// firstComplete runs each form from the current position until one reads the
// whole statement. Databricks parses with ANTLR, which tries every
// alternative of a rule over the whole statement, so a word such as TABLE is
// a keyword in one form and an object's name in the next.
func (p *Parser) firstComplete(forms ...func() error) error {
	for i, form := range forms {
		forms[i] = func() error {
			if err := form(); err != nil {
				return err
			}
			if !p.isStatementEnd() {
				return p.errorf("unexpected token %q", p.cur().Text)
			}
			return nil
		}
	}
	return p.firstOf(forms...)
}

// firstOf runs each form from the current position until one parses. The
// error of the form that read furthest is returned when none does.
func (p *Parser) firstOf(forms ...func() error) error {
	start := p.save()
	var furthest error
	furthestPos := -1
	for _, form := range forms {
		p.restore(start)
		err := form()
		if err == nil {
			return nil
		}
		var pe *ParseError
		if errors.As(err, &pe) && pe.Position > furthestPos {
			furthest, furthestPos = err, pe.Position
		}
	}
	return furthest
}

// stmtFrom builds a statement that ends at the last token read.
func (p *Parser) stmtFrom(start int, kind StmtKind, objectType, target string) *ParsedStmt {
	return &ParsedStmt{
		Kind:       kind,
		ObjectType: objectType,
		Target:     target,
		Loc:        Loc{Start: start, End: p.prevEnd()},
	}
}

// atParameterMarker reports whether a parameter marker, `?` or `:name`, comes
// at offset (sql-ref-parameter-marker).
func (p *Parser) atParameterMarker(offset int) bool {
	switch p.peek(offset).Kind {
	case tokQuestion:
		return true
	case tokColon:
		return p.peek(offset + 1).Kind.isIdentifier()
	}
	return false
}

func (p *Parser) matchParameterMarker() bool {
	if !p.atParameterMarker(0) {
		return false
	}
	if p.advance().Kind == tokColon {
		p.advance()
	}
	return true
}

// parseIntegerLit parses an INTEGER_VALUE, or a parameter marker in its
// place.
func (p *Parser) parseIntegerLit() error {
	if p.matchParameterMarker() {
		return nil
	}
	_, err := p.expect(tokInt)
	return err
}

// parseLikePattern parses [LIKE] 'pattern', if there is one.
func (p *Parser) parseLikePattern() error {
	if p.match(kwLIKE) || p.isStringLit() {
		return p.parseStringLit()
	}
	return nil
}
