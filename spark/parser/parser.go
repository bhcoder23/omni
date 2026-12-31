// Package parser implements Spark SQL syntax, derived from Omni databricks/parser.
package parser

import (
	"fmt"
	"strings"
)

// checkpoint stores parser cursor state for LL(k) backtracking.
type checkpoint struct {
	pos            int
	gtPending      int
	gtStart        int
	gtEnd          int
	parenDepth     int
	windowSpecSeen bool
	queryDepth     int
	hasTransform   bool

	limitLoc      Loc
	limitAll      bool
	offsetLoc     Loc
	tableRefCount int
	nameCount     int
	cteScopeCount int
}

type caseScanEntry struct {
	start       int
	end         int
	lastWhenPos int
	ends        int
}

type openCaseRun struct {
	parenDepth int
	count      int
}

// Parser tracks one script. A checkpoint also rolls back name occurrences.
type Parser struct {
	storedExpression      bool
	src                   string
	toks                  []Token
	pos                   int
	gtPending             int
	gtStart               int
	gtEnd                 int
	depth                 int
	parenDepth            int
	openCaseRuns          []openCaseRun
	caseScanCache         []caseScanEntry
	caseScanConfirmedOpen map[int]int
	matchingClose         []int
	lparenRunStart        int
	lparenRunEnd          int

	inFromStatement     bool
	sawCalendarInterval bool
	disallowColumnRefs  bool
	inWindowFrameBound  bool

	windowSpecSeen bool

	queryDepth   int
	hasTransform bool

	sourceParen int // token that opens an INSERT's source, see findSourceParen

	limitLoc  Loc
	limitAll  bool
	offsetLoc Loc
	tableRefs []TableRef
	names     []NameRef
	cteScopes []map[string]struct{}

	// inMultiInsertFrom is set while the FROM clause of a multi-insert query
	// (SqlBaseParser.g4:624, fromClause multiInsertQueryBody+) is parsed.
	inMultiInsertFrom bool
}

// Parse parses a Spark SQL script and keeps absolute byte ranges.
// See Spark 3.5.3 SqlBaseParser.g4, singleStatement and dmlStatementNoWith.
func Parse(sql string) (*ParseResult, error) {
	toks, err := lex(sql)
	if err != nil {
		return nil, err
	}
	p := &Parser{
		src:  sql,
		toks: toks,
	}
	if p.cur().Kind == tokEOF {
		return nil, p.errorf("empty SQL input")
	}
	var stmts []Statement
	for p.cur().Kind != tokEOF {
		p.resetQueryMeta()
		stmt, err := p.parseStatementOrSetReset()
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, stmt)
		if p.cur().Kind == tokEOF {
			break
		}
		if !p.match(tokSemicolon) {
			return nil, p.errorf("unexpected trailing token %q", p.cur().Text)
		}
		for p.match(tokSemicolon) {
		}
	}
	return &ParseResult{Statements: stmts, Names: p.names}, nil
}

func (p *Parser) save() checkpoint {
	return checkpoint{
		pos:            p.pos,
		gtPending:      p.gtPending,
		gtStart:        p.gtStart,
		gtEnd:          p.gtEnd,
		parenDepth:     p.parenDepth,
		windowSpecSeen: p.windowSpecSeen,
		queryDepth:     p.queryDepth,
		hasTransform:   p.hasTransform,

		limitLoc:      p.limitLoc,
		limitAll:      p.limitAll,
		offsetLoc:     p.offsetLoc,
		tableRefCount: len(p.tableRefs),
		nameCount:     len(p.names),
		cteScopeCount: len(p.cteScopes),
	}
}

func (p *Parser) restore(cp checkpoint) {
	p.pos = cp.pos
	p.gtPending = cp.gtPending
	p.gtStart = cp.gtStart
	p.gtEnd = cp.gtEnd
	p.parenDepth = cp.parenDepth
	p.windowSpecSeen = cp.windowSpecSeen
	p.queryDepth = cp.queryDepth
	p.hasTransform = cp.hasTransform

	p.limitLoc = cp.limitLoc
	p.limitAll = cp.limitAll
	p.offsetLoc = cp.offsetLoc
	if cp.tableRefCount < len(p.tableRefs) {
		p.tableRefs = p.tableRefs[:cp.tableRefCount]
	}
	p.names = p.names[:cp.nameCount]
	if cp.cteScopeCount < len(p.cteScopes) {
		p.cteScopes = p.cteScopes[:cp.cteScopeCount]
	}
}

func (p *Parser) resetQueryMeta() {
	p.hasTransform = false

	p.limitLoc = Loc{}
	p.limitAll = false
	p.offsetLoc = Loc{}
	p.tableRefs = nil
	p.cteScopes = nil
}

func (p *Parser) takeTableRefs() []TableRef {
	if len(p.tableRefs) == 0 {
		return nil
	}
	refs := make([]TableRef, len(p.tableRefs))
	copy(refs, p.tableRefs)
	p.tableRefs = nil
	return refs
}

func (p *Parser) isCTEInScope(name string) bool {
	if len(p.cteScopes) == 0 {
		return false
	}
	// TableRef.Parts is already unquoted. Literal backticks are data.
	norm := strings.ToLower(name)
	for i := len(p.cteScopes) - 1; i >= 0; i-- {
		if _, ok := p.cteScopes[i][norm]; ok {
			return true
		}
	}
	return false
}

// Spark resolves IDENTIFIER against the multipart name grammar. Only
// a single string literal is safe to resolve without evaluating expressions.
func (p *Parser) literalIdentifier(loc Loc) []string {
	if p.pos < 4 || p.toks[p.pos-4].Start != loc.Start || p.prevEnd() != loc.End {
		return nil
	}
	lit := p.toks[p.pos-2]
	if lit.Kind != tokString && lit.Kind != tokDoubleQuoted {
		return nil
	}
	value := unquoteStringLit(lit.Text)
	toks, err := lex(value)
	if err != nil {
		return nil
	}
	inner := Parser{src: value, toks: toks}
	_, parts, _, err := inner.parseMultipartIdentifierParts()
	if err != nil || inner.cur().Kind != tokEOF {
		return nil
	}
	return parts
}

func (p *Parser) recordTableRef(parts []string, loc Loc) {
	if len(parts) == 0 {
		parts = p.literalIdentifier(loc)
	}
	if len(parts) == 0 {
		p.names = append(p.names, NameRef{TableRef: TableRef{Loc: loc}, Dynamic: true})
		return
	}
	if len(parts) == 1 && p.isCTEInScope(parts[0]) {
		return
	}
	ref := TableRef{Parts: parts, Loc: loc}
	p.tableRefs = append(p.tableRefs, ref)
	p.names = append(p.names, NameRef{TableRef: ref})
}

// parseSourceTable parses and records the name of a source table, which
// can be a CTE of its WITH.
func (p *Parser) parseSourceTable() error {
	_, parts, loc, _, err := p.parseIdentifierReferenceParts()
	if err == nil {
		p.recordTableRef(parts, loc)
	}
	return err
}

// recordRoutineRef records the name of a routine called, where it is written out.
func (p *Parser) recordRoutineRef(kind NameKind, parts []string, loc Loc) {
	if len(parts) > 0 {
		p.names = append(p.names, NameRef{TableRef: TableRef{Parts: parts, Loc: loc}, Kind: kind})
	}
}

// parseNamedTable parses and records the name of a table a DML statement is on.
func (p *Parser) parseNamedTable() (string, error) {
	raw, parts, loc, dyn, err := p.parseIdentifierReferenceParts()
	if err == nil {
		if dyn {
			parts = p.literalIdentifier(loc)
			dyn = len(parts) == 0
		}
		p.names = append(p.names, NameRef{TableRef: TableRef{Parts: parts, Loc: loc}, Write: true, Dynamic: dyn})
	}
	return raw, err
}

func (p *Parser) cur() Token {
	if p.gtPending > 0 {
		return Token{Kind: tokGT, Text: ">", Start: p.gtStart, End: p.gtEnd}
	}
	if p.pos >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.pos]
}

func (p *Parser) peek(offset int) Token {
	if offset == 0 {
		return p.cur()
	}
	if p.gtPending > 0 {
		if offset < p.gtPending {
			return Token{Kind: tokGT, Text: ">", Start: p.gtStart, End: p.gtEnd}
		}
		offset -= p.gtPending
	}
	idx := p.pos + offset
	if idx < 0 {
		idx = 0
	}
	if idx >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[idx]
}

func (p *Parser) ensureMatchingClose() {
	if p.matchingClose != nil {
		return
	}
	mc := make([]int, len(p.toks))
	var stack []int
	for i, tok := range p.toks {
		switch tok.Kind {
		case tokLParen, tokLBracket:
			stack = append(stack, i)
		case tokRParen, tokRBracket:
			if len(stack) > 0 {
				openIdx := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				mc[openIdx] = i
			}
		case tokSemicolon:
			stack = stack[:0]
		}
	}
	p.matchingClose = mc
}

// matchingCloseOffset returns the peek offset of the ')' or ']' matching the
// '(' or '[' at openOffset (relative to p.cur()), or -1 if unmatched before
// ';' or EOF.
func (p *Parser) matchingCloseOffset(openOffset int) int {
	if p.gtPending > 0 {
		depth := 0
		for i := openOffset; ; i++ {
			k := p.peek(i).Kind
			if k == tokEOF || k == tokSemicolon {
				return -1
			}
			if k == tokLParen || k == tokLBracket {
				depth++
			} else if k == tokRParen || k == tokRBracket {
				depth--
				if depth == 0 {
					return i
				}
			}
		}
	}
	p.ensureMatchingClose()
	idx := p.pos + openOffset
	if idx < 0 || idx >= len(p.matchingClose) {
		return -1
	}
	closeIdx := p.matchingClose[idx]
	if closeIdx <= idx {
		return -1
	}
	return closeIdx - p.pos
}

// skipLParensOffset returns the first peek offset >= startOffset whose token is
// not '(', caching consecutive '(' runs so deeply nested parenthesized
// expressions do not rescan leading parens quadratically.
func (p *Parser) skipLParensOffset(startOffset int) int {
	if p.gtPending == 0 {
		abs := p.pos + startOffset
		if abs >= p.lparenRunStart && abs < p.lparenRunEnd {
			return p.lparenRunEnd - p.pos
		}
	}
	i := startOffset
	for p.peek(i).Kind == tokLParen {
		i++
	}
	if p.gtPending == 0 && i > startOffset {
		p.lparenRunStart = p.pos + startOffset
		p.lparenRunEnd = p.pos + i
	}
	return i
}

func (p *Parser) prevEnd() int {
	if p.gtPending > 0 {
		return p.gtEnd
	}
	if p.pos > 0 && p.pos-1 < len(p.toks) {
		return p.toks[p.pos-1].End
	}
	return 0
}

func (p *Parser) advance() Token {
	if p.gtPending > 0 {
		p.gtPending--
		return Token{Kind: tokGT, Text: ">", Start: p.gtStart, End: p.gtEnd}
	}
	tok := p.cur()
	if p.pos < len(p.toks)-1 {
		p.pos++
		if tok.Kind == tokLParen || tok.Kind == tokLBracket {
			p.parenDepth++
		} else if tok.Kind == tokRParen || tok.Kind == tokRBracket {
			p.parenDepth--
		}
	}
	return tok
}

func (p *Parser) match(kinds ...TokenKind) bool {
	k := p.cur().Kind
	for _, want := range kinds {
		if k == want {
			p.advance()
			return true
		}
	}
	return false
}

func (p *Parser) expect(kind TokenKind) (Token, error) {
	if p.cur().Kind == kind {
		return p.advance(), nil
	}
	return Token{}, p.errorf("unexpected token %q", p.cur().Text)
}

// expectGT consumes a '>' closing angle bracket in complex data types, splitting
// '>>' or '>>>' tokens cleanly when nested types like ARRAY<ARRAY<INT>> occur.
func (p *Parser) expectGT() error {
	if p.gtPending > 0 {
		p.gtPending--
		return nil
	}
	tok := p.cur()
	switch tok.Kind {
	case tokGT:
		p.advance()
		return nil
	case tokShiftRight:
		p.advance()
		p.gtPending = 1
		p.gtStart = tok.Start + 1
		p.gtEnd = tok.End
		return nil
	case tokShiftRightU:
		p.advance()
		p.gtPending = 2
		p.gtStart = tok.Start + 1
		p.gtEnd = tok.End
		return nil
	default:
		return p.errorf("expected '>', got %q", tok.Text)
	}
}

func (p *Parser) errorf(format string, args ...any) error {
	return &ParseError{
		Message:  fmt.Sprintf(format, args...),
		Position: p.cur().Start,
	}
}

// Every statement, including the child of EXPLAIN, owns its references.
func (p *Parser) parseStatementOrSetReset() (Statement, error) {
	first := len(p.names)
	stmt, err := p.statementBody()
	if err != nil {
		return nil, err
	}
	parsed := stmt.(*ParsedStmt)
	parsed.Names = p.names[first:len(p.names):len(p.names)]
	if len(parsed.Inserts) > 0 {
		n := len(parsed.Names)
		for _, branch := range parsed.Inserts {
			n -= len(branch.Names)
		}
		parsed.SharedNames = parsed.Names[:n:n]
	}
	return stmt, nil
}

func (p *Parser) statementBody() (Statement, error) {
	if p.cur().Kind == kwSET {
		if p.peek(1).Kind == kwCATALOG && !p.isStatementEndAt(2) {
			return p.parseSetCatalog()
		}
		return p.parseSetResetStatement()
	}
	if p.cur().Kind == kwRESET {
		return p.parseSetResetStatement()
	}
	return p.parseStatement()
}

func (p *Parser) isStatementEnd() bool {
	return p.cur().Kind == tokEOF || p.cur().Kind == tokSemicolon
}

func (p *Parser) parseStatement() (Statement, error) {
	if err := p.enterNesting(); err != nil {
		return nil, err
	}
	defer p.leaveNesting()

	start := p.cur().Start
	switch p.cur().Kind {
	case kwSELECT, kwVALUES, kwTABLE, tokLParen, kwMAP, kwREDUCE:
		p.resetQueryMeta()
		if err := p.parseQuery(); err != nil {
			return nil, err
		}
		return p.buildQueryStmt(start), nil

	case kwWITH, kwFROM, kwINSERT, kwUPDATE, kwDELETE, kwMERGE:
		// Spark singleStatement alternatives share the same optional WITH.
		// Only FROM is ambiguous between multi-insert and a query.
		if p.cur().Kind == kwWITH {
			if err := p.parseCTEs(); err != nil {
				return nil, err
			}
		}
		switch p.cur().Kind {
		case kwINSERT, kwUPDATE, kwDELETE, kwMERGE:
			stmt, err := p.parseDMLStatementNoWith()
			if err != nil {
				return nil, err
			}
			stmt.(*ParsedStmt).Loc.Start = start
			return stmt, nil
		case kwFROM:
			cp := p.save()
			if stmt, err := p.parseMultiInsertQuery(); err == nil && p.isStatementEnd() {
				stmt.(*ParsedStmt).Loc.Start = start
				return stmt, nil
			}
			p.restore(cp)
		}
		if err := p.parseQueryBody(); err != nil {
			return nil, err
		}
		return p.buildQueryStmt(start), nil

	case kwUSE:
		return p.parseUse()

	case kwSET:
		if p.peek(1).Kind == kwCATALOG && !p.isStatementEndAt(2) {
			return p.parseSetCatalog()
		}
		return nil, p.errorf("unexpected SET")

	case kwCREATE:
		return p.parseCreateStatement()

	case kwREPLACE:
		return p.parseReplaceTable()

	case kwALTER:
		return p.parseAlterStatement()

	case kwDROP:
		return p.parseDropStatement()

	case kwANALYZE:
		return p.parseAnalyze()

	case kwEXPLAIN:
		return p.parseExplain()

	case kwSHOW:
		return p.parseShow()

	case kwDESC, kwDESCRIBE:
		return p.parseDescribe()

	case kwCOMMENT:
		return p.parseCommentOn()

	case kwREFRESH:
		return p.parseRefresh()

	case kwCACHE:
		return p.parseCacheTable()

	case kwUNCACHE:
		return p.parseUncacheTable()

	case kwCLEAR:
		return p.parseClearCache()

	case kwLOAD:
		return p.parseLoadData()

	case kwTRUNCATE:
		return p.parseTruncateTable()

	case kwMSCK, kwREPAIR:
		return p.parseRepairTable()

	case kwLIST, kwADD:
		return p.parseManageResource()

	}

	return nil, p.errorf("unexpected token %q at start of statement", p.cur().Text)
}

func (p *Parser) buildQueryStmt(start int) *ParsedStmt {
	return &ParsedStmt{
		Kind:         StmtQuery,
		Loc:          Loc{Start: start, End: p.prevEnd()},
		HasTransform: p.hasTransform,

		LimitLoc:  p.limitLoc,
		LimitAll:  p.limitAll,
		OffsetLoc: p.offsetLoc,
		TableRefs: p.takeTableRefs(),
	}
}

func isWord(tok Token, upper string) bool {
	return strings.EqualFold(tok.Text, upper)
}
