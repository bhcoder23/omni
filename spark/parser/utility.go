package parser

import (
	"strings"
)

func (p *Parser) parseUse() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwUSE); err != nil {
		return nil, err
	}
	if p.isNamespace() && !p.isStatementEndAt(1) {
		cp := p.save()
		p.advance()
		if target, parts, _, _, err := p.parseIdentifierReferenceParts(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtUse, Object: parts, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)
	}

	target, parts, _, _, err := p.parseIdentifierReferenceParts()
	if err != nil {
		return nil, err
	}
	return &ParsedStmt{Kind: StmtUse, Object: parts, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) isStatementEndAt(offset int) bool {
	k := p.peek(offset).Kind
	return k == tokEOF || k == tokSemicolon
}

func (p *Parser) parseSetCatalog() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwSET); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwCATALOG); err != nil {
		return nil, err
	}
	var target, catalog string
	var err error
	if p.isStringLit() {
		target = p.cur().Text
		catalog = unquoteStringLit(target)
		err = p.parseStringLit()
	} else {
		target, err = p.parseIdentifier()
		catalog = unquoteIdentPart(target)
	}
	if err != nil {
		return nil, err
	}
	return &ParsedStmt{Kind: StmtSetCatalog, Object: []string{catalog}, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

// parseSetResetStatement implements setResetStatement from SqlBaseParser.g4:
//
//	setResetStatement
//	    : SET ROLE .*?
//	    | SET TIME ZONE interval
//	    | SET TIME ZONE timezone
//	    | SET TIME ZONE .*?
//	    | SET variable assignmentList
//	    | SET variable ( multipartIdentifierList ) = ( query )
//	    | SET configKey = configValue
//	    | SET configKey (= .*?)?
//	    | SET .*? = configValue
//	    | SET .*?
//	    | RESET configKey
//	    | RESET .*?
//	    ;
func (p *Parser) parseSetResetStatement() (Statement, error) {
	start := p.cur().Start
	if p.match(kwRESET) {
		afterResetPos := p.prevEnd()
		if p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtReset, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		for !p.isStatementEnd() {
			p.advance()
		}
		endPos := p.prevEnd()
		raw := strings.TrimSpace(p.src[afterResetPos:endPos])
		if !isValidSparkSetKey(raw) {
			return nil, p.errorf("invalid configuration key %q in RESET statement", raw)
		}
		return &ParsedStmt{Kind: StmtReset, Loc: Loc{Start: start, End: endPos}}, nil
	}

	if _, err := p.expect(kwSET); err != nil {
		return nil, err
	}
	afterSetPos := p.prevEnd()
	if p.isStatementEnd() {
		return &ParsedStmt{Kind: StmtSet, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}

	// SET ROLE ... is rejected by Spark v4.0.5 (INVALID_STATEMENT_OR_CLAUSE).
	if p.cur().Kind == kwROLE {
		return nil, p.errorf("SET ROLE is not valid")
	}

	// SET TIME ZONE (interval | stringLit | LOCAL)
	if p.cur().Kind == kwTIME && p.peek(1).Kind == kwZONE {
		p.advance()
		p.advance()
		if p.isStatementEnd() {
			return nil, p.errorf("expected timezone or interval after SET TIME ZONE")
		}
		if p.cur().Kind == kwINTERVAL {
			months, micros, err := p.parseIntervalWithDuration()
			if err != nil {
				return nil, err
			}
			const maxOffsetUS int64 = 18 * 3600 * 1_000_000
			if months != 0 || micros%1_000_000 != 0 || micros < -maxOffsetUS || micros > maxOffsetUS {
				return nil, p.errorf("timezone interval offset must be a whole number of seconds in [-18:00, +18:00]")
			}
			return &ParsedStmt{Kind: StmtSet, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		if p.match(kwLOCAL) || p.parseStringLit() == nil {
			return &ParsedStmt{Kind: StmtSet, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		return nil, p.errorf("invalid timezone in SET TIME ZONE")
	}

	// General Spark SET configuration:
	//   SET                 (already handled)
	//   SET -v
	//   SET key             (single quoted key or unquoted text without whitespace)
	//   SET key = value     (non-empty key without unquoted whitespace; value may be arbitrary)
	for !p.isStatementEnd() {
		p.advance()
	}
	endPos := p.prevEnd()
	raw := strings.TrimSpace(p.src[afterSetPos:endPos])
	if raw == "" || raw == "-v" {
		return &ParsedStmt{Kind: StmtSet, Loc: Loc{Start: start, End: endPos}}, nil
	}
	if !isValidSparkSetTail(raw) {
		return nil, p.errorf("invalid SET syntax %q; expected 'SET', 'SET key', or 'SET key=value'", raw)
	}
	return &ParsedStmt{Kind: StmtSet, Loc: Loc{Start: start, End: endPos}}, nil
}

// isValidSparkSetTail validates the trimmed text after SET for either
// `key` or `key = value`, parsing backtick-quoted keys as whole tokens so
// `=` inside a quoted key is not mistaken for the assignment separator.
func isValidSparkSetTail(raw string) bool {
	if raw == "" {
		return false
	}
	if raw[0] == '`' {
		end := -1
		for i := 1; i < len(raw); i++ {
			if raw[i] == '`' {
				if i+1 < len(raw) && raw[i+1] == '`' {
					i++
					continue
				}
				end = i
				break
			}
		}
		if end < 0 {
			return false
		}
		rest := strings.TrimSpace(raw[end+1:])
		return rest == "" || rest[0] == '='
	}
	if eqIdx := strings.IndexByte(raw, '='); eqIdx >= 0 {
		key := strings.TrimSpace(raw[:eqIdx])
		return isValidSparkSetKey(key)
	}
	return isValidSparkSetKey(raw)
}

func isValidSparkSetKey(key string) bool {
	if key == "" {
		return false
	}
	if key[0] == '`' {
		if len(key) < 2 || key[len(key)-1] != '`' {
			return false
		}
		for i := 1; i < len(key)-1; i++ {
			if key[i] == '`' {
				if i+1 < len(key)-1 && key[i+1] == '`' {
					i++
					continue
				}
				return false
			}
		}
		return true
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == ':'
		if !ok {
			return false
		}
	}
	return true
}

func (p *Parser) parseAnalyze() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwANALYZE); err != nil {
		return nil, err
	}
	if p.match(kwTABLES) {
		if p.match(kwFROM, kwIN) {
			if _, err := p.parseIdentifierReference(); err != nil {
				return nil, err
			}
		}
		if _, err := p.expect(kwCOMPUTE); err != nil {
			return nil, err
		}
		if _, err := p.expect(kwSTATISTICS); err != nil {
			return nil, err
		}
		if !p.isStatementEnd() {
			if p.cur().Kind == tokIdent && isWord(p.cur(), "NOSCAN") {
				p.advance()
			} else {
				return nil, p.errorf("expected NOSCAN after COMPUTE STATISTICS, got %q", p.cur().Text)
			}
		}
		return &ParsedStmt{Kind: StmtAnalyze, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	if p.cur().Kind == kwPARTITION {
		if err := p.parsePartitionSpec(false); err != nil {
			return nil, err
		}
	}
	if _, err := p.expect(kwCOMPUTE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwSTATISTICS); err != nil {
		return nil, err
	}
	if p.cur().Kind == kwFOR {
		cp := p.save()
		p.advance()
		if p.match(kwALL) {
			if _, err := p.expect(kwCOLUMNS); err == nil {
				return &ParsedStmt{Kind: StmtAnalyze, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
			}
		} else if p.match(kwCOLUMNS) {
			if err := p.parseIdentifierSeq(); err == nil {
				return &ParsedStmt{Kind: StmtAnalyze, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
			}
		}
		p.restore(cp)
	}
	if !p.isStatementEnd() {
		if p.cur().Kind == tokIdent && isWord(p.cur(), "NOSCAN") {
			p.advance()
		} else {
			return nil, p.errorf("expected NOSCAN after COMPUTE STATISTICS, got %q", p.cur().Text)
		}
	}
	return &ParsedStmt{Kind: StmtAnalyze, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseExplain() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwEXPLAIN); err != nil {
		return nil, err
	}
	if p.cur().Kind == kwLOGICAL {
		return nil, p.errorf("EXPLAIN LOGICAL is not valid")
	}
	mode := ""
	switch p.cur().Kind {
	case kwFORMATTED, kwEXTENDED, kwCODEGEN, kwCOST:
		mode = strings.ToUpper(p.advance().Text)
	}
	inner, err := p.parseStatementOrSetReset()
	if err != nil {
		return nil, err
	}
	return &ParsedStmt{
		Kind:        StmtExplain,
		ExplainMode: mode,
		Inner:       inner,
		Loc:         Loc{Start: start, End: p.prevEnd()},
	}, nil
}

func (p *Parser) parseShow() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwSHOW); err != nil {
		return nil, err
	}
	switch p.cur().Kind {
	case kwNAMESPACES, kwDATABASES, kwSCHEMAS:
		p.advance()
		if p.match(kwFROM, kwIN) {
			if _, err := p.parseMultipartIdentifier(); err != nil {
				return nil, err
			}
		}
		if err := p.parseLikePattern(); err != nil {
			return nil, err
		}

	case kwTABLES:
		p.advance()
		if p.match(kwFROM, kwIN) {
			if _, err := p.parseIdentifierReference(); err != nil {
				return nil, err
			}
		}
		if err := p.parseLikePattern(); err != nil {
			return nil, err
		}

	case kwTABLE:
		p.advance()
		if _, err := p.expect(kwEXTENDED); err != nil {
			return nil, err
		}
		if p.match(kwFROM, kwIN) {
			if _, err := p.parseIdentifierReference(); err != nil {
				return nil, err
			}
		}
		if _, err := p.expect(kwLIKE); err != nil {
			return nil, err
		}
		if err := p.parseStringLit(); err != nil {
			return nil, err
		}
		if p.cur().Kind == kwPARTITION {
			if err := p.parsePartitionSpec(true); err != nil {
				return nil, err
			}
		}

	case kwTBLPROPERTIES:
		p.advance()
		if err := p.parseSourceTable(); err != nil {
			return nil, err
		}
		if p.match(tokLParen) {
			if _, err := p.parsePropertyKey(); err != nil {
				return nil, err
			}
			if _, err := p.expect(tokRParen); err != nil {
				return nil, err
			}
		}

	case kwCOLUMNS:
		p.advance()
		if !p.match(kwFROM, kwIN) {
			return nil, p.errorf("expected FROM or IN after SHOW COLUMNS")
		}
		_, parts, loc, _, err := p.parseIdentifierReferenceParts()
		if err != nil {
			return nil, err
		}
		if p.match(kwFROM, kwIN) {
			_, namespace, _, err := p.parseMultipartIdentifierParts()
			if err != nil {
				return nil, err
			}
			// SHOW COLUMNS FROM t IN db names t at its own source span.
			if len(parts) == 1 {
				parts = append(namespace, parts...)
			}
		}
		p.recordTableRef(parts, loc)

	case kwVIEWS:
		p.advance()
		if p.match(kwFROM, kwIN) {
			if _, err := p.parseIdentifierReference(); err != nil {
				return nil, err
			}
		}
		if err := p.parseLikePattern(); err != nil {
			return nil, err
		}

	case kwPARTITIONS:
		p.advance()
		if err := p.parseSourceTable(); err != nil {
			return nil, err
		}
		if p.cur().Kind == kwPARTITION {
			if err := p.parsePartitionSpec(true); err != nil {
				return nil, err
			}
		}

	case kwCREATE:
		p.advance()
		if _, err := p.expect(kwTABLE); err != nil {
			return nil, err
		}
		if err := p.parseSourceTable(); err != nil {
			return nil, err
		}
		if p.match(kwAS) {
			if _, err := p.expect(kwSERDE); err != nil {
				return nil, err
			}
		}

	case kwCURRENT:
		p.advance()
		if !p.matchNamespace() {
			return nil, p.errorf("expected NAMESPACE, DATABASE or SCHEMA after SHOW CURRENT")
		}

	case kwCATALOGS:
		p.advance()
		if err := p.parseLikePattern(); err != nil {
			return nil, err
		}

	case kwFUNCTIONS:
		return p.parseShowFunctionsTail(start)

	default:
		// SHOW (USER | SYSTEM | ALL) FUNCTIONS ...
		if p.cur().Kind.isIdentifier() && p.peek(1).Kind == kwFUNCTIONS {
			scope := p.advance().Text
			if !isValidShowFunctionsScope(scope) {
				return nil, p.errorf("SHOW %s FUNCTIONS is not supported; expected USER, SYSTEM, or ALL", scope)
			}
			return p.parseShowFunctionsTail(start)
		}
		return nil, p.errorf("unexpected token %q after SHOW", p.cur().Text)
	}

	return &ParsedStmt{Kind: StmtShow, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseShowFunctionsTail(start int) (Statement, error) {
	if _, err := p.expect(kwFUNCTIONS); err != nil {
		return nil, err
	}
	// SHOW [kind] FUNCTIONS [{FROM | IN} schema] [[LIKE] {function | 'pattern'}]
	// (sql-ref-syntax-aux-show-functions). A lone FROM, IN or LIKE at the end
	// is the function's name, and after a schema only a pattern may come.
	scoped := (p.cur().Kind == kwFROM || p.cur().Kind == kwIN) && !p.isStatementEndAt(1)
	if scoped {
		p.advance()
		if _, err := p.parseIdentifierReference(); err != nil {
			return nil, err
		}
	}
	if p.cur().Kind == kwLIKE && p.peek(1).Kind != tokDot && !p.isStatementEndAt(1) {
		p.advance()
	}
	switch {
	case p.isStatementEnd():
	case p.isStringLit():
		if err := p.parseStringLit(); err != nil {
			return nil, err
		}
	case scoped:
		return nil, p.errorf("the pattern of SHOW FUNCTIONS must be a string, got %q", p.cur().Text)
	default:
		if _, err := p.parseMultipartIdentifier(); err != nil {
			return nil, err
		}
	}
	return &ParsedStmt{Kind: StmtShow, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseDescribe() (Statement, error) {
	start := p.cur().Start
	if !p.match(kwDESC, kwDESCRIBE) {
		return nil, p.errorf("expected DESC or DESCRIBE")
	}
	cp := p.save()

	// 1. DESCRIBE FUNCTION EXTENDED? describeFuncName
	if p.cur().Kind == kwFUNCTION {
		p.advance()
		if p.cur().Kind == kwEXTENDED && !p.isStatementEndAt(1) {
			p.advance()
		}
		if err := p.parseDescribeFuncName(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtDescribe, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)
	}

	// 2. DESCRIBE namespace EXTENDED? identifierReference
	if p.isNamespace() && !p.isStatementEndAt(1) {
		p.advance()
		if p.cur().Kind == kwEXTENDED && !p.isStatementEndAt(1) {
			p.advance()
		}
		if target, err := p.parseIdentifierReference(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtDescribe, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)
	}

	// 3. DESCRIBE QUERY? query
	if p.cur().Kind == kwQUERY {
		p.advance()
		if err := p.parseQuery(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtDescribe, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)
	}
	if p.looksLikeQueryStart() && p.cur().Kind != kwTABLE &&
		!(p.peek(1).Kind == kwPARTITION && p.peek(2).Kind == tokLParen) {
		if err := p.parseQuery(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtDescribe, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)
	}

	// 4. DESCRIBE TABLE? (EXTENDED | FORMATTED)? identifierReference partitionSpec? describeColName? (AS JSON)?
	hasTable := p.cur().Kind == kwTABLE
	if hasTable && !p.isStatementEndAt(1) && p.peek(1).Kind != tokDot &&
		!(p.peek(1).Kind == kwAS && p.peek(2).Kind == kwJSON && p.isStatementEndAt(3)) &&
		!(p.peek(1).Kind == kwPARTITION && p.peek(2).Kind == tokLParen) {
		p.advance()
		if target, ok := p.tryParseDescribeRelationBody(); ok {
			return &ParsedStmt{Kind: StmtDescribe, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)
	}
	if target, ok := p.tryParseDescribeRelationBody(); ok {
		return &ParsedStmt{Kind: StmtDescribe, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}
	p.restore(cp)

	// Fallback: DESCRIBE TABLE identRef ... as query (`TABLE identRef` with set/pipe/organization clauses).
	if hasTable {
		if err := p.parseQuery(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtDescribe, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)
	}

	return nil, p.errorf("invalid DESCRIBE statement")
}

func (p *Parser) tryParseDescribeRelationBody() (string, bool) {
	if (p.cur().Kind == kwEXTENDED || p.cur().Kind == kwFORMATTED) && !p.isStatementEndAt(1) {
		cpOpt := p.save()
		p.advance()
		if target, err := p.parseDescribeRelationTail(); err == nil && p.isStatementEnd() {
			return target, true
		}
		p.restore(cpOpt)
	}
	if target, err := p.parseDescribeRelationTail(); err == nil && p.isStatementEnd() {
		return target, true
	}
	return "", false
}

func (p *Parser) parseDescribeRelationTail() (string, error) {
	target, parts, loc, _, err := p.parseIdentifierReferenceParts()
	if err != nil {
		return "", err
	}
	hasPartition := false
	if p.cur().Kind == kwPARTITION {
		if p.peek(1).Kind == tokLParen {
			if err := p.parsePartitionSpec(true); err != nil {
				return "", err
			}
			hasPartition = true
		}
	}
	if !p.isStatementEnd() {
		if hasPartition {
			return "", p.errorf("DESCRIBE TABLE column for a specific partition is not supported")
		}
		if _, err := p.parseMultipartIdentifier(); err != nil {
			return "", err
		}
	}
	p.recordTableRef(parts, loc)
	return target, nil
}

func (p *Parser) parseDescribeFuncName() error {
	if p.isStringLit() {
		return p.parseStringLit()
	}
	if p.isComparisonOp() || p.isDescribeOp() {
		p.advance()
		return nil
	}
	_, err := p.parseIdentifierReference()
	return err
}

func (p *Parser) isDescribeOp() bool {
	switch p.cur().Kind {
	case tokPlus, tokMinus, tokAsterisk, tokSlash, tokPercent, kwDIV,
		tokTilde, tokAmpersand, tokPipe, tokConcatPipe, tokHat,
		kwOR, kwAND, kwIN, kwNOT,
		tokBang:
		return true
	}
	return false
}

func (p *Parser) parseRefresh() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwREFRESH); err != nil {
		return nil, err
	}
	// SqlBaseParser.g4:323-325: REFRESH TABLE identifierReference, REFRESH
	// FUNCTION identifierReference, or REFRESH (stringLit | .*?). Text after
	// TABLE or FUNCTION that is no identifierReference to the end, as in
	// REFRESH TABLE(a), is the .*? resource path Spark falls back to.
	if (p.cur().Kind == kwTABLE || p.cur().Kind == kwFUNCTION) && !p.isStatementEndAt(1) {
		cp := p.save()
		p.advance()
		target, err := p.parseIdentifierReference()
		if err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtRefresh, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cp)

	}
	if p.isStringLit() {
		if err := p.parseStringLit(); err != nil {
			return nil, err
		}
		return &ParsedStmt{Kind: StmtRefresh, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}
	// Spark v4.0.5 `REFRESH .*?` accepts trailing top-level `;` (e.g. `REFRESH;`,
	// `REFRESH;;`) by capturing `;` as the resource path, while rejecting bare
	// `REFRESH` at EOF and unquoted paths containing whitespace (including inside
	// BEGIN ... END compound bodies).
	if p.cur().Kind == tokSemicolon {
		p.advance()
		return &ParsedStmt{Kind: StmtRefresh, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}
	if p.isStatementEnd() {
		return nil, p.errorf("resource path cannot be empty in REFRESH statement")
	}
	pathStart := p.cur().Start
	for !p.isStatementEnd() {
		p.advance()
	}
	endPos := p.prevEnd()
	rawPath := strings.TrimSpace(p.src[pathStart:endPos])
	if rawPath == "" || strings.ContainsAny(rawPath, " \t\n\r") {
		return nil, p.errorf("unquoted REFRESH resource path %q cannot contain whitespace", rawPath)
	}
	return &ParsedStmt{Kind: StmtRefresh, Loc: Loc{Start: start, End: endPos}}, nil
}

func (p *Parser) parseCacheTable() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCACHE); err != nil {
		return nil, err
	}
	p.match(kwLAZY)
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	if p.match(kwOPTIONS) {
		if err := p.parsePropertyList(); err != nil {
			return nil, err
		}
	}
	if p.match(kwAS) || !p.isStatementEnd() {
		if isQualifiedIdent(target) {
			return nil, p.errorf("CACHE TABLE AS SELECT cannot specify a qualified table name %q", target)
		}
		if err := p.parseQuery(); err != nil {
			return nil, err
		}
	}
	return &ParsedStmt{Kind: StmtCache, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseUncacheTable() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwUNCACHE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	p.matchIfExists()
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	return &ParsedStmt{Kind: StmtUncache, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseClearCache() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCLEAR); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwCACHE); err != nil {
		return nil, err
	}
	return &ParsedStmt{Kind: StmtClearCache, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseManageResource() (Statement, error) {
	start := p.cur().Start
	if !p.match(kwADD, kwLIST) {
		return nil, p.errorf("expected ADD or LIST")
	}
	resType, err := p.parseIdentifier()
	if err != nil {
		return nil, err
	}
	if !isValidManageResourceType(resType) {
		return nil, p.errorf("unsupported resource type %q; expected JAR, FILE, or ARCHIVE", resType)
	}
	for !p.isStatementEnd() {
		p.advance()
	}
	return &ParsedStmt{Kind: StmtManageResource, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

// sharedObjects are the keywords before an object's name in ALTER SHARE.
func (p *Parser) parseCommentOn() (Statement, error) {
	start := p.cur().Start
	if err := p.expectWords("COMMENT", "ON"); err != nil {
		return nil, err
	}
	object := p.cur().Text
	if !p.matchNamespace() && !p.match(kwTABLE) {
		return nil, p.errorf("expected namespace or table")
	}
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	if err = p.parseIsComment(); err != nil {
		return nil, err
	}
	return p.stmtFrom(start, StmtComment, object, target), nil
}

func (p *Parser) parseIsComment() error {
	if _, err := p.expect(kwIS); err != nil {
		return err
	}
	if p.match(kwNULL) {
		return nil
	}
	return p.parseStringLit()
}

func (p *Parser) parseRepairTable() (Statement, error) {
	start := p.cur().Start
	p.match(kwMSCK)
	if _, err := p.expect(kwREPAIR); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	if p.match(kwADD, kwDROP, kwSYNC) {
		if _, err := p.expect(kwPARTITIONS); err != nil {
			return nil, err
		}
	}
	return p.stmtFrom(start, StmtRepair, "", target), nil
}
