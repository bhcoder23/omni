package parser

import "strings"

func (p *Parser) parseDMLStatementNoWith() (Statement, error) {
	switch p.cur().Kind {
	case kwINSERT:
		return p.parseSingleInsertQuery()
	case kwDELETE:
		return p.parseDeleteFromTable()
	case kwUPDATE:
		return p.parseUpdateTable()
	case kwMERGE:
		return p.parseMergeIntoTable()
	default:
		return nil, p.errorf("expected DML statement, got %q", p.cur().Text)
	}
}

func (p *Parser) parseSingleInsertQuery() (Statement, error) {
	start := p.cur().Start
	cp := p.save()
	ambiguous := p.hasAmbiguousInsertTableTarget()
	target, err := p.parseInsertIntoWithTable(true)
	if err == nil {
		if err = p.parseQuery(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtInsert, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
	}
	if !ambiguous {
		if err != nil {
			return nil, err
		}
		return &ParsedStmt{Kind: StmtInsert, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}
	p.restore(cp)
	target, err = p.parseInsertIntoWithTable(false)
	if err != nil {
		return nil, err
	}
	if err := p.parseQuery(); err != nil {
		return nil, err
	}
	return &ParsedStmt{Kind: StmtInsert, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseMultiInsertQuery() (Statement, error) {
	start := p.cur().Start
	prev := p.inMultiInsertFrom
	p.inMultiInsertFrom = true
	err := p.parseFromClause()
	p.inMultiInsertFrom = prev
	if err != nil {
		return nil, err
	}
	// Spark AstBuilder.visitMultiInsertQuery shares one FROM across
	// branches. Keep branch references in disjoint slices of the name log.

	var branches []InsertBranch
	for p.cur().Kind == kwINSERT {
		first := len(p.names)
		branchStart := p.cur().Start
		cp := p.save()
		ambiguous := p.hasAmbiguousInsertTableTarget()
		_, err := p.parseInsertIntoWithTable(true)
		if err == nil {
			err = p.parseFromStatementBody()
		}
		if (err != nil || (!p.isStatementEnd() && p.cur().Kind != kwINSERT)) && ambiguous {
			p.restore(cp)
			if _, err = p.parseInsertIntoWithTable(false); err != nil {
				return nil, err
			}
			if err = p.parseFromStatementBody(); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		branches = append(branches, InsertBranch{Loc: Loc{Start: branchStart, End: p.prevEnd()}, Names: p.names[first:len(p.names):len(p.names)]})
	}
	if len(branches) == 0 {
		return nil, p.errorf("expected INSERT in multi-insert query")
	}
	return &ParsedStmt{Kind: StmtMultiInsert, Inserts: branches, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

// hasAmbiguousInsertTableTarget reports whether `INSERT (INTO|OVERWRITE) TABLE <kw>`
// is followed by a keyword (`SELECT`, `FROM`, `WITH`, `VALUES`, `TABLE`, `MAP`, `REDUCE`)
// where `TABLE` could be either the optional keyword before a keyword-named target
// (`INSERT INTO TABLE select SELECT 1`) or the target table itself
// (`INSERT INTO table SELECT select FROM t`, `INSERT INTO table TABLE t`).
func (p *Parser) hasAmbiguousInsertTableTarget() bool {
	if p.cur().Kind != kwINSERT {
		return false
	}
	const into = 1
	if p.peek(into).Kind != kwINTO && p.peek(into).Kind != kwOVERWRITE {
		return false
	}
	if p.peek(into+1).Kind != kwTABLE {
		return false
	}
	switch p.peek(into + 2).Kind {
	case kwSELECT, kwFROM, kwWITH, kwVALUES, kwTABLE, kwMAP, kwREDUCE:
		return true
	}
	return false
}

// Spark 3.5.3 SqlBaseParser.g4: insertInto.
func (p *Parser) parseInsertIntoWithTable(allowOptionalTable bool) (string, error) {
	if _, err := p.expect(kwINSERT); err != nil {
		return "", err
	}

	if p.match(kwOVERWRITE) {
		if p.cur().Kind == kwLOCAL || p.cur().Kind == kwDIRECTORY {
			cpDir := p.save()
			p.match(kwLOCAL)
			if p.match(kwDIRECTORY) {
				if p.cur().Kind == kwUSING {
					if err := p.parseTableProvider(); err == nil {
						hasPathOpt := false
						if p.match(kwOPTIONS) {
							keys, err := p.parsePropertyListWithKeys()
							if err != nil {
								return "", err
							}
							for k := range keys {
								if strings.EqualFold(k, "path") {
									hasPathOpt = true
									break
								}
							}
						}
						if !hasPathOpt {
							return "", p.errorf("INSERT OVERWRITE DIRECTORY USING requires either a directory path or 'path' in OPTIONS")
						}
						return "", nil
					}
				} else if p.isStringLit() {
					p.advance()
					if p.cur().Kind == kwUSING {
						if err := p.parseTableProvider(); err != nil {
							return "", err
						}
						if p.match(kwOPTIONS) {
							keys, err := p.parsePropertyListWithKeys()
							if err != nil {
								return "", err
							}
							for k := range keys {
								if strings.EqualFold(k, "path") {
									return "", p.errorf("INSERT OVERWRITE DIRECTORY cannot specify both a directory path and 'path' in OPTIONS")
								}
							}
						}
						return "", nil
					}
					var rowFmt rowFormatKind
					var storedAsFormat string
					if p.cur().Kind == kwROW && p.peek(1).Kind == kwFORMAT {
						rf, err := p.parseRowFormatKind()
						if err != nil {
							return "", err
						}
						rowFmt = rf
					}
					if p.cur().Kind == kwSTORED {
						ff, err := p.parseCreateFileFormat(true)
						if err != nil {
							return "", err
						}
						storedAsFormat = ff
					}
					if msg := validateRowAndFileFormat(rowFmt, storedAsFormat); msg != "" {
						return "", p.errorf("%s", msg)
					}
					return "", nil
				}
			}
			// Not a directory insert (e.g. `INSERT OVERWRITE DIRECTORY SELECT a` where DIRECTORY is a table name).
			p.restore(cpDir)
		}
		if allowOptionalTable && p.isOptionalInsertTableKeyword() {
			p.advance()
		}
		target, err := p.parseNamedTable()
		if err != nil {
			return "", err
		}
		p.names[len(p.names)-1].Overwrite = true
		if p.cur().Kind == kwPARTITION {
			hasDynamic, err := p.parsePartitionSpecDynamic(false)
			if err != nil {
				return "", err
			}
			if p.cur().Kind == kwIF {
				if hasDynamic {
					return "", p.errorf("INSERT OVERWRITE with IF NOT EXISTS is not allowed for dynamic partitions")
				}
				p.advance()
				if _, err := p.expect(kwNOT); err != nil {
					return "", err
				}
				if _, err := p.expect(kwEXISTS); err != nil {
					return "", err
				}
			}
		}
		if p.cur().Kind == kwBY && p.peek(1).Kind == kwNAME {
			p.advance()
			p.advance()
		} else if p.cur().Kind == tokLParen {
			cp := p.save()
			if err := p.parseIdentifierList(); err == nil && p.looksLikeQueryStart() {
				// column list before query
			} else {
				p.restore(cp)
			}
		}
		return target, nil
	}

	if _, err := p.expect(kwINTO); err != nil {
		return "", err
	}

	if allowOptionalTable && p.isOptionalInsertTableKeyword() {
		p.advance()
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return "", err
	}
	if p.cur().Kind == kwPARTITION {
		if err := p.parsePartitionSpec(false); err != nil {
			return "", err
		}
		return target, p.parseInsertColumns()
	}
	if p.cur().Kind != kwREPLACE {
		return target, p.parseInsertColumns()
	}
	p.names[len(p.names)-1].Overwrite = true
	return target, p.parseInsertReplace()
}

// parseInsertColumns parses [BY NAME | (columns)] before the source of an
// INSERT.
func (p *Parser) parseInsertColumns() error {
	if p.cur().Kind == kwBY && p.peek(1).Kind == kwNAME {
		p.advance()
		p.advance()
		return nil
	}
	if p.cur().Kind != tokLParen {
		return nil
	}
	cp := p.save()
	if err := p.parseIdentifierList(); err != nil {
		p.restore(cp)
		return nil
	}
	if !p.looksLikeQueryStart() {
		p.restore(cp)
	}
	return nil
}

func (p *Parser) parseInsertReplace() error {
	if _, err := p.expect(kwREPLACE); err != nil {
		return err
	}
	if _, err := p.expect(kwWHERE); err != nil {
		return err
	}
	prev := p.sourceParen
	p.sourceParen = p.findSourceParen()
	defer func() { p.sourceParen = prev }()
	return p.parseBooleanExpression()
}

// findSourceParen returns the position of the parenthesis that opens the
// source of an INSERT after its REPLACE condition, or 0. Without it,
// REPLACE ON a.b = c (SELECT 1) would read c(SELECT 1) as a call.
func (p *Parser) findSourceParen() int {
	for off := 0; ; off++ {
		switch p.peek(off).Kind {
		case tokEOF, tokSemicolon, tokRParen:
			return 0
		case tokLParen, tokLBracket:
			end := p.matchingCloseOffset(off)
			if end < 0 {
				return 0
			}
			if p.peek(off).Kind == tokLParen && p.startsWithQueryKeywordAt(off, true) {
				after := end + 1
				if p.peek(after).Kind == kwAS {
					after++
				}
				if p.isStatementEndAt(end+1) || p.isStatementEndAt(after+1) || p.peek(after+1).Kind == tokLParen ||
					p.peek(end+1).Kind == kwUNION || p.peek(end+1).Kind == kwINTERSECT || p.peek(end+1).Kind == kwEXCEPT {
					return p.pos + off
				}
			}
			off = end
		}
	}
}

// isOptionalInsertTableKeyword reports whether `TABLE` after `INSERT INTO` or
// `INSERT OVERWRITE` acts as the optional `TABLE` keyword rather than a target
// table or namespace named `table` (e.g. `INSERT INTO table VALUES (1)`,
// `INSERT INTO table.t VALUES (1)`, `INSERT OVERWRITE table SELECT 1`).
func (p *Parser) isOptionalInsertTableKeyword() bool {
	if p.cur().Kind != kwTABLE {
		return false
	}
	next := p.peek(1).Kind
	switch next {
	case tokEOF, tokSemicolon, tokDot, tokLParen:
		return false
	case kwSELECT, kwFROM, kwWITH, kwVALUES:
		after := p.peek(2).Kind
		return after == tokDot || after == tokLParen ||
			after == kwSELECT || after == kwFROM || after == kwWITH ||
			after == kwVALUES || after == kwTABLE || after == kwMAP || after == kwREDUCE ||
			after == kwPARTITION || after == kwBY || after == kwREPLACE || after == kwIF
	case kwPARTITION:
		return p.peek(2).Kind != tokLParen
	case kwBY:
		return p.peek(2).Kind != kwNAME
	case kwREPLACE:
		return p.peek(2).Kind != kwWHERE && p.peek(2).Kind != kwUSING && p.peek(2).Kind != kwON
	case kwIF:
		return p.peek(2).Kind != kwNOT
	}
	return next.isIdentifier() || next == kwIDENTIFIER
}

func (p *Parser) parseDeleteFromTable() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwDELETE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwFROM); err != nil {
		return nil, err
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if err := p.parseDMLTableAlias(len(p.names) - 1); err != nil {
		return nil, err
	}
	if p.cur().Kind == kwWHERE {
		if err := p.parseWhereClause(); err != nil {
			return nil, err
		}
	}
	return &ParsedStmt{Kind: StmtDelete, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseUpdateTable() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwUPDATE); err != nil {
		return nil, err
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if err := p.parseDMLTableAlias(len(p.names) - 1); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwSET); err != nil {
		return nil, err
	}
	if err := p.parseAssignmentList(); err != nil {
		return nil, err
	}
	if p.cur().Kind == kwWHERE {
		if err := p.parseWhereClause(); err != nil {
			return nil, err
		}
	}
	return &ParsedStmt{Kind: StmtUpdate, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseAssignmentList() error {
	if err := p.parseAssignment(); err != nil {
		return err
	}
	for p.match(tokComma) {
		if err := p.parseAssignment(); err != nil {
			return err
		}
	}
	return nil
}

func (p *Parser) parseAssignment() error {
	if _, err := p.parseMultipartIdentifier(); err != nil {
		return err
	}
	if _, err := p.expect(tokEq); err != nil {
		return err
	}
	return p.parseExpression()
}

func (p *Parser) parseMergeIntoTable() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwMERGE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwINTO); err != nil {
		return nil, err
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if err := p.parseDMLTableAlias(len(p.names) - 1); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwUSING); err != nil {
		return nil, err
	}
	source := -1
	if p.match(tokLParen) {
		if err := p.parseQuery(); err != nil {
			return nil, err
		}
		if _, err := p.expect(tokRParen); err != nil {
			return nil, err
		}
	} else {
		first := len(p.names)
		if err := p.parseSourceTable(); err != nil {
			return nil, err
		}
		if len(p.names) > first {
			source = len(p.names) - 1
		}
	}
	if err := p.parseDMLTableAlias(source); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwON); err != nil {
		return nil, err
	}
	if err := p.parseBooleanExpression(); err != nil {
		return nil, err
	}
	// matchedClause* notMatchedClause* notMatchedBySourceClause*
	// Every non-final clause of each kind must specify an AND condition,
	// and at least one WHEN clause is required (Spark MERGE_WITHOUT_WHEN).
	var actions []StmtKind
	prevUnconditional := false
	for p.cur().Kind == kwWHEN && p.peek(1).Kind == kwMATCHED {
		if prevUnconditional {
			return nil, p.errorf("non-final WHEN MATCHED clause must have an AND condition")
		}
		p.advance()
		p.advance()
		hasCond := false
		if p.match(kwAND) {
			hasCond = true
			if err := p.parseBooleanExpression(); err != nil {
				return nil, err
			}
		}
		if _, err := p.expect(kwTHEN); err != nil {
			return nil, err
		}
		actions = append(actions, StmtKind(strings.ToUpper(p.cur().Text)))
		if err := p.parseMatchedAction(); err != nil {
			return nil, err
		}
		prevUnconditional = !hasCond
	}
	prevUnconditional = false
	for p.cur().Kind == kwWHEN && p.isNotAt(1) && p.peek(2).Kind == kwMATCHED &&
		!(p.peek(3).Kind == kwBY && p.peek(4).Kind == kwSOURCE) {
		if prevUnconditional {
			return nil, p.errorf("non-final WHEN NOT MATCHED clause must have an AND condition")
		}
		p.advance()
		p.advance()
		p.advance()
		if p.cur().Kind == kwBY && p.peek(1).Kind == kwTARGET {
			p.advance()
			p.advance()
		}
		hasCond := false
		if p.match(kwAND) {
			hasCond = true
			if err := p.parseBooleanExpression(); err != nil {
				return nil, err
			}
		}
		if _, err := p.expect(kwTHEN); err != nil {
			return nil, err
		}
		actions = append(actions, StmtInsert)
		if err := p.parseNotMatchedAction(); err != nil {
			return nil, err
		}
		prevUnconditional = !hasCond
	}
	prevUnconditional = false
	for p.cur().Kind == kwWHEN && p.isNotAt(1) && p.peek(2).Kind == kwMATCHED &&
		p.peek(3).Kind == kwBY && p.peek(4).Kind == kwSOURCE {
		if prevUnconditional {
			return nil, p.errorf("non-final WHEN NOT MATCHED BY SOURCE clause must have an AND condition")
		}
		p.advance()
		p.advance()
		p.advance()
		p.advance()
		p.advance()
		hasCond := false
		if p.match(kwAND) {
			hasCond = true
			if err := p.parseBooleanExpression(); err != nil {
				return nil, err
			}
		}
		if _, err := p.expect(kwTHEN); err != nil {
			return nil, err
		}
		actions = append(actions, StmtKind(strings.ToUpper(p.cur().Text)))
		if err := p.parseNotMatchedBySourceAction(); err != nil {
			return nil, err
		}
		prevUnconditional = !hasCond
	}
	if len(actions) == 0 {
		return nil, p.errorf("MERGE statement requires at least one WHEN clause")
	}
	return &ParsedStmt{Kind: StmtMerge, MergeActions: actions, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

// isNotAt reports whether the token at offset is MERGE's errorCapturingNot
// (SqlBaseParser.g4:1127): NOT or !, which Spark v4.0.5 takes in WHEN NOT
// MATCHED (see isNot).
func (p *Parser) isNotAt(offset int) bool {
	return p.peek(offset).Kind == kwNOT || p.peek(offset).Kind == tokBang
}

func (p *Parser) parseMatchedAction() error {
	if p.match(kwDELETE) {
		return nil
	}
	if _, err := p.expect(kwUPDATE); err != nil {
		return err
	}
	if _, err := p.expect(kwSET); err != nil {
		return err
	}
	if p.match(tokAsterisk) {
		return nil
	}
	return p.parseAssignmentList()
}

func (p *Parser) parseNotMatchedAction() error {
	if _, err := p.expect(kwINSERT); err != nil {
		return err
	}
	if p.match(tokAsterisk) {
		return nil
	}
	if _, err := p.expect(tokLParen); err != nil {
		return err
	}
	colCount := 0
	if _, err := p.parseMultipartIdentifier(); err != nil {
		return err
	}
	colCount++
	for p.match(tokComma) {
		if _, err := p.parseMultipartIdentifier(); err != nil {
			return err
		}
		colCount++
	}
	if _, err := p.expect(tokRParen); err != nil {
		return err
	}
	if _, err := p.expect(kwVALUES); err != nil {
		return err
	}
	if _, err := p.expect(tokLParen); err != nil {
		return err
	}
	valCount := 0
	if err := p.parseExpression(); err != nil {
		return err
	}
	valCount++
	for p.match(tokComma) {
		if err := p.parseExpression(); err != nil {
			return err
		}
		valCount++
	}
	if _, err := p.expect(tokRParen); err != nil {
		return err
	}
	if colCount != valCount {
		return p.errorf("MERGE INSERT column count (%d) does not match value count (%d)", colCount, valCount)
	}
	return nil
}

func (p *Parser) parseNotMatchedBySourceAction() error {
	if p.match(kwDELETE) {
		return nil
	}
	if _, err := p.expect(kwUPDATE); err != nil {
		return err
	}
	if _, err := p.expect(kwSET); err != nil {
		return err
	}
	return p.parseAssignmentList()
}

func (p *Parser) parseLoadData() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwLOAD); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwDATA); err != nil {
		return nil, err
	}
	p.match(kwLOCAL)
	if _, err := p.expect(kwINPATH); err != nil {
		return nil, err
	}
	if err := p.parseStringLit(); err != nil {
		return nil, err
	}
	overwrite := p.match(kwOVERWRITE)
	if _, err := p.expect(kwINTO); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if p.cur().Kind == kwPARTITION {
		if err := p.parsePartitionSpec(true); err != nil {
			return nil, err
		}
	}
	p.names[len(p.names)-1].Overwrite = overwrite
	return &ParsedStmt{Kind: StmtLoadData, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseTruncateTable() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwTRUNCATE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if p.cur().Kind == kwPARTITION {
		if err := p.parsePartitionSpec(true); err != nil {
			return nil, err
		}
	}
	return &ParsedStmt{Kind: StmtTruncate, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}
