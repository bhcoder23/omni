package parser

func (p *Parser) parseCreateStatement() (Statement, error) {
	start := p.cur().Start
	cp := p.save()
	if p.peek(1).Kind == kwINDEX {
		return p.parseCreateIndex()
	}

	if p.peek(1).Kind == kwNAMESPACE || p.peek(1).Kind == kwDATABASE || p.peek(1).Kind == kwSCHEMA {
		return p.parseCreateNamespace()
	}
	// Look past CREATE [OR REPLACE] [GLOBAL] [TEMPORARY] [EXTERNAL].
	i := 1
	orReplace := p.peek(i).Kind == kwOR && p.peek(i+1).Kind == kwREPLACE
	if orReplace {
		i += 2
	}
	if orReplace && p.peek(i).Kind == kwTABLE {
		return p.parseReplaceTable()
	}
	if p.peek(i).Kind == kwGLOBAL {
		i++
	}
	if p.peek(i).Kind == kwTEMPORARY {
		i++
	}
	if p.peek(i).Kind == kwEXTERNAL {
		i++
	}

	switch p.peek(i).Kind {
	case kwTABLE:
		// Try CREATE TABLE ... LIKE first if LIKE appears after table name, else regular CREATE TABLE.
		stmt, err := p.parseCreateTableLike()
		if err == nil && p.isStatementEnd() {
			return stmt, nil
		}
		p.restore(cp)
		return p.parseCreateTable()
	case kwVIEW:
		var stmt Statement
		err := p.firstComplete(func() (err error) {
			stmt, err = p.parseCreateView()
			return err
		}, func() (err error) {
			stmt, err = p.parseCreateTempViewUsing()
			return err
		})
		return stmt, err
	case kwFUNCTION:
		return p.parseCreateFunction()
	}

	return nil, &ParseError{Message: "unexpected CREATE statement", Position: start}
}

func (p *Parser) matchIfNotExists() bool {
	if p.cur().Kind == kwIF && (p.peek(1).Kind == kwNOT || p.peek(1).Kind == tokBang) && p.peek(2).Kind == kwEXISTS {
		p.advance()
		p.advance()
		p.advance()
		return true
	}
	return false
}

func (p *Parser) matchIfExists() bool {
	if p.cur().Kind == kwIF && p.peek(1).Kind == kwEXISTS {
		p.advance()
		p.advance()
		return true
	}
	return false
}

func (p *Parser) parseCreateNamespace() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCREATE); err != nil {
		return nil, err
	}
	if !p.matchNamespace() {
		return nil, p.errorf("expected NAMESPACE, DATABASE, or SCHEMA")
	}
	p.matchIfNotExists()
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	var seenComment, seenLocation, seenProps bool
	for {
		switch p.cur().Kind {
		case kwCOMMENT:
			if seenComment {
				return nil, p.errorf("duplicate COMMENT clause in CREATE NAMESPACE")
			}
			seenComment = true
			if err := p.parseCommentSpec(); err != nil {
				return nil, err
			}
		case kwLOCATION:
			if seenLocation {
				return nil, p.errorf("duplicate LOCATION clause in CREATE NAMESPACE")
			}
			seenLocation = true
			if err := p.parseLocationSpec(); err != nil {
				return nil, err
			}
		case kwWITH:
			if seenProps {
				return nil, p.errorf("duplicate PROPERTIES clause in CREATE NAMESPACE")
			}
			seenProps = true
			p.advance()
			if !p.match(kwDBPROPERTIES, kwPROPERTIES) {
				return nil, p.errorf("expected DBPROPERTIES or PROPERTIES after WITH")
			}
			if err := p.parseNamespacePropertyList(); err != nil {
				return nil, err
			}
		default:
			return &ParsedStmt{Kind: StmtCreateNamespace, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
	}
}

func (p *Parser) parseCreateTable() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCREATE); err != nil {
		return nil, err
	}
	form := createTable
	if p.match(kwTEMPORARY) {
		form = createTempTable
	} else if p.match(kwEXTERNAL) {
		form = createExternalTable
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	if p.matchIfNotExists() && form == createTempTable {
		return nil, p.errorf("temporary tables cannot specify IF NOT EXISTS")
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if err := p.parseCreateOrReplaceTableBody(form); err != nil {
		return nil, err
	}
	return &ParsedStmt{Kind: StmtCreateTable, Temporary: form == createTempTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseReplaceTable() (Statement, error) {
	start := p.cur().Start
	if p.match(kwCREATE) {
		if _, err := p.expect(kwOR); err != nil {
			return nil, err
		}
	}
	if _, err := p.expect(kwREPLACE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if err := p.parseCreateOrReplaceTableBody(replaceTable); err != nil {
		return nil, err
	}
	return &ParsedStmt{Kind: StmtReplaceTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

// tableForm says which statement a table's body belongs to.
type tableForm int

const (
	createTable tableForm = iota
	createExternalTable
	createTempTable
	replaceTable
)

func (p *Parser) parseCreateOrReplaceTableBody(form tableForm) error {
	hasColDefs := p.cur().Kind == tokLParen && !p.looksLikeQueryStart()
	if hasColDefs {
		if err := p.createColumns(); err != nil {
			return err
		}
	}
	hasUsing := false
	if p.cur().Kind == kwUSING {
		hasUsing = true
		if err := p.parseTableProvider(); err != nil {
			return err
		}
	}
	if form == createTempTable && !hasUsing {
		return p.errorf("temporary tables require USING")
	}
	hasTypedPartitionCols, err := p.parseCreateTableClauses(hasUsing)
	if err != nil {
		return err
	}
	if form == createTempTable {
		return nil
	}
	if p.match(kwAS) {
		if hasColDefs {
			return p.errorf("CREATE/REPLACE TABLE AS SELECT cannot specify a column list")
		}
		if hasTypedPartitionCols {
			return p.errorf("CREATE/REPLACE TABLE AS SELECT cannot specify partition column types")
		}
		if err := p.parseQuery(); err != nil {
			return err
		}
	} else if p.looksLikeQueryStart() {
		if hasColDefs {
			return p.errorf("CREATE/REPLACE TABLE AS SELECT cannot specify a column list")
		}
		if hasTypedPartitionCols {
			return p.errorf("CREATE/REPLACE TABLE AS SELECT cannot specify partition column types")
		}
		if err := p.parseQuery(); err != nil {
			return err
		}
	}
	return nil
}

func (p *Parser) parseCreateTableClauses(hasUsing bool) (bool, error) {
	var (
		hasOptions            bool
		hasOptionsPath        bool
		hasPartitionedBy      bool
		hasTypedPartitionCols bool

		hasClusteredBy bool
		hasRowFormat   bool
		rowFmt         rowFormatKind
		hasStoredAs    bool
		storedAsFormat string
		hasLocation    bool
		hasComment     bool

		hasTblProps bool
	)
	for {
		switch p.cur().Kind {
		case kwOPTIONS:
			if hasOptions {
				return false, p.errorf("duplicate OPTIONS clause in CREATE TABLE")
			}
			hasOptions = true
			p.advance()
			optPath, err := p.parseExpressionPropertyList()
			if err != nil {
				return false, err
			}
			if optPath {
				hasOptionsPath = true
			}
		case kwPARTITIONED:
			if hasPartitionedBy {
				return false, p.errorf("duplicate PARTITIONED BY clause in CREATE TABLE")
			}

			hasPartitionedBy = true
			p.advance()
			if _, err := p.expect(kwBY); err != nil {
				return false, err
			}
			typed, err := p.parsePartitionFieldList()
			if err != nil {
				return false, err
			}
			if typed {
				hasTypedPartitionCols = true
			}
		case kwSKEWED:
			return false, p.errorf("CREATE TABLE ... SKEWED BY is not valid")
		case kwCLUSTERED:
			if hasClusteredBy {
				return false, p.errorf("duplicate CLUSTERED BY clause in CREATE TABLE")
			}

			hasClusteredBy = true
			if err := p.parseBucketSpec(); err != nil {
				return false, err
			}
		case kwROW:
			if hasUsing {
				return false, p.errorf("ROW FORMAT cannot be combined with USING")
			}
			if hasRowFormat {
				return false, p.errorf("duplicate ROW FORMAT clause in CREATE TABLE")
			}
			hasRowFormat = true
			rf, err := p.parseRowFormatKind()
			if err != nil {
				return false, err
			}
			rowFmt = rf
		case kwSTORED:
			if hasUsing {
				return false, p.errorf("STORED AS cannot be combined with USING")
			}
			if hasStoredAs {
				return false, p.errorf("duplicate STORED AS clause in CREATE TABLE")
			}
			hasStoredAs = true
			ff, err := p.parseCreateFileFormat(false)
			if err != nil {
				return false, err
			}
			storedAsFormat = ff
		case kwLOCATION:
			if hasLocation {
				return false, p.errorf("duplicate LOCATION clause in CREATE TABLE")
			}
			hasLocation = true
			if err := p.parseLocationSpec(); err != nil {
				return false, err
			}
		case kwCOMMENT:
			if hasComment {
				return false, p.errorf("duplicate COMMENT clause in CREATE TABLE")
			}
			hasComment = true
			if err := p.parseCommentSpec(); err != nil {
				return false, err
			}
		case kwTBLPROPERTIES:
			if hasTblProps {
				return false, p.errorf("duplicate TBLPROPERTIES clause in CREATE TABLE")
			}
			hasTblProps = true
			p.advance()
			if err := p.parseTablePropertyList(); err != nil {
				return false, err
			}
		default:
			if hasOptionsPath && hasLocation {
				return false, p.errorf("duplicated table paths: LOCATION and OPTIONS path cannot both be specified")
			}
			if msg := validateRowAndFileFormat(rowFmt, storedAsFormat); msg != "" {
				return false, p.errorf("%s", msg)
			}
			return hasTypedPartitionCols, nil
		}
	}
}

// CREATE TABLE LIKE uses tableIdentifier, not a dynamic identifierReference.
func (p *Parser) parseTableIdentifier(write bool) (string, error) {
	raw, parts, loc, err := p.parseMultipartIdentifierParts()
	if err != nil {
		return "", err
	}
	if len(parts) > 2 {
		return "", p.errorf("expected [database.]table")
	}
	if write {
		p.names = append(p.names, NameRef{TableRef: TableRef{Parts: parts, Loc: loc}, Write: true})
	} else {
		p.recordTableRef(parts, loc)
	}
	return raw, nil
}

func (p *Parser) parseCreateTableLike() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCREATE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	p.matchIfNotExists()
	target, err := p.parseTableIdentifier(true)
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(kwLIKE); err != nil {
		return nil, err
	}
	if _, err := p.parseTableIdentifier(false); err != nil {
		return nil, err
	}
	var hasUsing, hasRowFormat, hasStoredAs, hasLocation, hasTblProps bool
	var rowFmt rowFormatKind
	var storedAsFormat string
	for {
		switch p.cur().Kind {
		case kwUSING:
			if hasUsing {
				return nil, p.errorf("duplicate USING clause in CREATE TABLE LIKE")
			}
			hasUsing = true
			if err := p.parseTableProvider(); err != nil {
				return nil, err
			}
		case kwROW:
			if hasRowFormat {
				return nil, p.errorf("duplicate ROW FORMAT clause in CREATE TABLE LIKE")
			}
			hasRowFormat = true
			rf, err := p.parseRowFormatKind()
			if err != nil {
				return nil, err
			}
			rowFmt = rf
		case kwSTORED:
			if hasStoredAs {
				return nil, p.errorf("duplicate STORED AS clause in CREATE TABLE LIKE")
			}
			hasStoredAs = true
			ff, err := p.parseCreateFileFormat(true)
			if err != nil {
				return nil, err
			}
			storedAsFormat = ff
		case kwLOCATION:
			if hasLocation {
				return nil, p.errorf("duplicate LOCATION clause in CREATE TABLE LIKE")
			}
			hasLocation = true
			if err := p.parseLocationSpec(); err != nil {
				return nil, err
			}
		case kwTBLPROPERTIES:
			if hasTblProps {
				return nil, p.errorf("duplicate TBLPROPERTIES clause in CREATE TABLE LIKE")
			}
			hasTblProps = true
			p.advance()
			if err := p.parseTablePropertyList(); err != nil {
				return nil, err
			}
		default:
			if hasUsing && (hasRowFormat || hasStoredAs) {
				return nil, p.errorf("CREATE TABLE LIKE cannot combine USING with ROW FORMAT or STORED AS")
			}
			if msg := validateRowAndFileFormat(rowFmt, storedAsFormat); msg != "" {
				return nil, p.errorf("%s", msg)
			}
			// SparkSqlAstBuilder.visitCreateTableLike requires a file format
			// beside ROW FORMAT SERDE (_LEGACY_ERROR_TEMP_0047: 'ROW FORMAT'
			// must be used with 'STORED AS').
			if rowFmt == rowFormatSerde && !hasStoredAs {
				return nil, p.errorf("CREATE TABLE LIKE: ROW FORMAT SERDE must be used with STORED AS")
			}
			return &ParsedStmt{Kind: StmtCreateTableLike, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
	}
}

func (p *Parser) parseCreateView() (Statement, error) {
	prev := p.storedExpression
	p.storedExpression = true
	defer func() { p.storedExpression = prev }()
	start := p.cur().Start
	if _, err := p.expect(kwCREATE); err != nil {
		return nil, err
	}
	isReplace := false
	if p.match(kwOR) {
		if _, err := p.expect(kwREPLACE); err != nil {
			return nil, err
		}
		isReplace = true
	}
	isTemp := false
	global := p.match(kwGLOBAL)
	if global {
		if _, err := p.expect(kwTEMPORARY); err != nil {
			return nil, err
		}
		isTemp = true
	} else if p.match(kwTEMPORARY) {
		isTemp = true
	}
	if _, err := p.expect(kwVIEW); err != nil {
		return nil, err
	}
	ifNotExists := p.matchIfNotExists()
	if isReplace && ifNotExists {
		return nil, p.errorf("CREATE OR REPLACE VIEW cannot specify IF NOT EXISTS")
	}
	if isTemp && ifNotExists {
		return nil, p.errorf("CREATE TEMPORARY VIEW cannot specify IF NOT EXISTS")
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	targetLoc := p.names[len(p.names)-1].Loc
	if isTemp && isQualifiedIdent(target) {
		return nil, p.errorf("temporary view name %q cannot be qualified", target)
	}
	if p.cur().Kind == tokLParen {
		if err := p.parseIdentifierCommentList(); err != nil {
			return nil, err
		}
	}
	var seenComment, seenTblProps bool
	for {
		switch p.cur().Kind {
		case kwCOMMENT:
			if seenComment {
				return nil, p.errorf("duplicate COMMENT clause in CREATE VIEW")
			}
			seenComment = true
			if err := p.parseCommentSpec(); err != nil {
				return nil, err
			}
		case kwPARTITIONED:
			return nil, p.errorf("CREATE VIEW ... PARTITIONED ON is not valid")
		case kwTBLPROPERTIES:
			if seenTblProps {
				return nil, p.errorf("duplicate TBLPROPERTIES clause in CREATE VIEW")
			}
			seenTblProps = true
			p.advance()
			if err := p.parsePropertyList(); err != nil {
				return nil, err
			}
		default:
			goto expectAs
		}
	}
expectAs:
	if isTemp && seenTblProps {
		return nil, p.errorf("TBLPROPERTIES is not allowed on CREATE TEMPORARY VIEW")
	}
	if _, err := p.expect(kwAS); err != nil {
		return nil, err
	}
	p.resetQueryMeta()
	if err := p.parseQuery(); err != nil {
		return nil, err
	}
	return &ParsedStmt{
		Kind: StmtCreateView, Temporary: isTemp, Global: global,
		Target:    target,
		TargetLoc: targetLoc,
		TableRefs: p.takeTableRefs(),
		Loc:       Loc{Start: start, End: p.prevEnd()},
	}, nil
}

func (p *Parser) parseCreateTempViewUsing() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCREATE); err != nil {
		return nil, err
	}
	if p.match(kwOR) {
		if _, err := p.expect(kwREPLACE); err != nil {
			return nil, err
		}
	}
	global := p.match(kwGLOBAL)
	if _, err := p.expect(kwTEMPORARY); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwVIEW); err != nil {
		return nil, err
	}
	target, err := p.parseNamedTable()
	if err != nil {
		return nil, err
	}
	if isQualifiedIdent(target) {
		return nil, p.errorf("temporary view name %q cannot be qualified", target)
	}
	if p.match(tokLParen) {
		if err := p.parseColTypeList(); err != nil {
			return nil, err
		}
		if _, err := p.expect(tokRParen); err != nil {
			return nil, err
		}
	}
	if err := p.parseTableProvider(); err != nil {
		return nil, err
	}
	if p.match(kwOPTIONS) {
		if err := p.parsePropertyList(); err != nil {
			return nil, err
		}
	}
	return &ParsedStmt{Kind: StmtCreateView, Temporary: true, Global: global, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseCreateFunction() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCREATE); err != nil {
		return nil, err
	}
	isReplace := false
	if p.match(kwOR) {
		if _, err := p.expect(kwREPLACE); err != nil {
			return nil, err
		}
		isReplace = true
	}
	isTemp := p.match(kwTEMPORARY)
	if _, err := p.expect(kwFUNCTION); err != nil {
		return nil, err
	}
	ifNotExists := p.matchIfNotExists()
	if isReplace && ifNotExists {
		return nil, p.errorf("CREATE OR REPLACE FUNCTION cannot specify IF NOT EXISTS")
	}
	if isTemp && ifNotExists {
		return nil, p.errorf("CREATE TEMPORARY FUNCTION cannot specify IF NOT EXISTS")
	}
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	if isTemp && isQualifiedIdent(target) {
		return nil, p.errorf("temporary function name %q cannot be qualified", target)
	}

	// Class-based function: AS stringLit (USING resource (, resource)*)?
	if _, err := p.expect(kwAS); err != nil {
		return nil, err
	}
	if err := p.parseStringLit(); err != nil {
		return nil, err
	}
	if p.match(kwUSING) {
		for {
			resType, err := p.parseIdentifier()
			if err != nil {
				return nil, err
			}
			if !isValidFunctionResourceType(resType) {
				return nil, p.errorf("unsupported function resource type %q; expected JAR, FILE, or ARCHIVE", resType)
			}
			if err := p.parseStringLit(); err != nil {
				return nil, err
			}
			if !p.match(tokComma) {
				break
			}
		}
	}
	return &ParsedStmt{Kind: StmtCreateFunction, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseAlterStatement() (Statement, error) {
	switch p.peek(1).Kind {
	case kwNAMESPACE, kwDATABASE, kwSCHEMA:
		return p.parseAlterNamespace()
	case kwTABLE:
		return p.parseAlterTable()
	case kwVIEW:
		return p.parseAlterView()
	}
	return nil, p.errorf("expected namespace, table or view after ALTER")
}

func (p *Parser) parseAlterNamespace() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwALTER); err != nil {
		return nil, err
	}
	if !p.matchNamespace() {
		return nil, p.errorf("expected NAMESPACE, DATABASE, or SCHEMA")
	}
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}
	if p.match(kwSET) {
		if p.cur().Kind == kwLOCATION {
			if err := p.parseLocationSpec(); err != nil {
				return nil, err
			}
			return &ParsedStmt{Kind: StmtAlterNamespace, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		if !p.match(kwDBPROPERTIES, kwPROPERTIES) {
			return nil, p.errorf("expected DBPROPERTIES, PROPERTIES, or LOCATION")
		}
		if err := p.parseNamespacePropertyList(); err != nil {
			return nil, err
		}
		return &ParsedStmt{Kind: StmtAlterNamespace, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}
	return nil, p.errorf("expected SET in ALTER NAMESPACE")
}

func (p *Parser) parseAlterView() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwALTER); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwVIEW); err != nil {
		return nil, err
	}
	target, _, targetLoc, _, err := p.parseIdentifierReferenceParts()
	if err != nil {
		return nil, err
	}
	switch p.cur().Kind {
	case kwRENAME:
		p.advance()
		if _, err := p.expect(kwTO); err != nil {
			return nil, err
		}
		if _, err := p.parseMultipartIdentifier(); err != nil {
			return nil, err
		}
	case kwSET:
		p.advance()
		if _, err := p.expect(kwTBLPROPERTIES); err != nil {
			return nil, err
		}
		if err := p.parsePropertyList(); err != nil {
			return nil, err
		}
	case kwUNSET:
		p.advance()
		if _, err := p.expect(kwTBLPROPERTIES); err != nil {
			return nil, err
		}
		if p.match(kwIF) {
			if _, err := p.expect(kwEXISTS); err != nil {
				return nil, err
			}
		}
		if err := p.parsePropertyKeyList(); err != nil {
			return nil, err
		}
	case kwADD:
		p.advance()
		if p.match(kwIF) {
			if !p.matchNot() {
				return nil, p.errorf("expected NOT after IF")
			}
			if _, err := p.expect(kwEXISTS); err != nil {
				return nil, err
			}
		}
		if err := p.parsePartitionSpecLocation(); err != nil {
			return nil, err
		}
		for p.cur().Kind == kwPARTITION {
			if err := p.parsePartitionSpecLocation(); err != nil {
				return nil, err
			}
		}
	case kwDROP:
		p.advance()
		if p.match(kwIF) {
			if _, err := p.expect(kwEXISTS); err != nil {
				return nil, err
			}
		}
		if err := p.parsePartitionSpec(true); err != nil {
			return nil, err
		}
		for p.match(tokComma) {
			if err := p.parsePartitionSpec(true); err != nil {
				return nil, err
			}
		}
		p.match(kwPURGE)
	case kwWITH:
		p.resetQueryMeta()
		if err := p.parseQuery(); err != nil {
			return nil, err
		}
		return &ParsedStmt{Kind: StmtAlterView, Target: target, TargetLoc: targetLoc, TableRefs: p.takeTableRefs(), Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	case kwAS:
		p.advance()
		p.resetQueryMeta()
		if err := p.parseQuery(); err != nil {
			return nil, err
		}
		return &ParsedStmt{Kind: StmtAlterView, Target: target, TargetLoc: targetLoc, TableRefs: p.takeTableRefs(), Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	default:
		p.resetQueryMeta()
		if err := p.parseQuery(); err != nil {
			return nil, err
		}
		return &ParsedStmt{Kind: StmtAlterView, Target: target, TargetLoc: targetLoc, TableRefs: p.takeTableRefs(), Loc: Loc{Start: start, End: p.prevEnd()}}, nil
	}
	return &ParsedStmt{Kind: StmtAlterView, Target: target, TargetLoc: targetLoc, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseAlterTable() (Statement, error) {
	start := p.cur().Start

	if _, err := p.expect(kwALTER); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwTABLE); err != nil {
		return nil, err
	}
	target, err := p.parseIdentifierReference()
	if err != nil {
		return nil, err
	}

	// Optional leading partitionSpec (used by hiveChangeColumn, hiveReplaceColumns,
	// setTableSerDe, renameTablePartition, setTableLocation).
	if p.cur().Kind == kwPARTITION {
		if err := p.parsePartitionSpec(true); err != nil {
			return nil, err
		}
		switch p.cur().Kind {
		case kwRENAME:
			p.advance()
			if _, err := p.expect(kwTO); err != nil {
				return nil, err
			}
			if err := p.parsePartitionSpec(true); err != nil {
				return nil, err
			}
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		case kwCHANGE:
			if err := p.parseHiveChangeColumnTail(); err != nil {
				return nil, err
			}
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		case kwREPLACE:
			if err := p.parseHiveReplaceColumnsTail(); err != nil {
				return nil, err
			}
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		case kwSET:
			if err := p.parseAlterTableSetWithOptionalPart(true); err != nil {
				return nil, err
			}
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		default:
			return nil, p.errorf("unexpected token %q after PARTITION in ALTER TABLE", p.cur().Text)
		}
	}

	switch p.cur().Kind {
	case kwADD:
		p.advance()
		if p.match(kwCOLUMN, kwCOLUMNS) {
			if p.match(tokLParen) {
				if err := p.parseQualifiedColTypeWithPositionList(); err != nil {
					return nil, err
				}
				if _, err := p.expect(tokRParen); err != nil {
					return nil, err
				}
			} else {
				if err := p.parseQualifiedColTypeWithPositionList(); err != nil {
					return nil, err
				}
			}
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		if p.match(kwIF) {
			if !p.matchNot() {
				return nil, p.errorf("expected NOT")
			}
			if _, err := p.expect(kwEXISTS); err != nil {
				return nil, err
			}
		}
		if err := p.parsePartitionSpecLocation(); err != nil {
			return nil, err
		}
		for p.cur().Kind == kwPARTITION {
			if err := p.parsePartitionSpecLocation(); err != nil {
				return nil, err
			}
		}

	case kwRENAME:
		p.advance()
		if p.match(kwCOLUMN) {
			if _, err := p.parseMultipartIdentifier(); err != nil {
				return nil, err
			}
			if _, err := p.expect(kwTO); err != nil {
				return nil, err
			}
			if _, err := p.parseErrorCapturingIdentifier(); err != nil {
				return nil, err
			}
		} else {
			if _, err := p.expect(kwTO); err != nil {
				return nil, err
			}
			if _, err := p.parseMultipartIdentifier(); err != nil {
				return nil, err
			}
		}

	case kwDROP:
		p.advance()
		if p.match(kwCOLUMN, kwCOLUMNS) {
			p.matchIfExists()
			if p.match(tokLParen) {
				if err := p.parseMultipartIdentifierList(); err != nil {
					return nil, err
				}
				if _, err := p.expect(tokRParen); err != nil {
					return nil, err
				}
			} else {
				if err := p.parseMultipartIdentifierList(); err != nil {
					return nil, err
				}
			}
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		if p.match(kwIF) {
			if _, err := p.expect(kwEXISTS); err != nil {
				return nil, err
			}
		}
		if err := p.parsePartitionSpec(true); err != nil {
			return nil, err
		}
		for p.match(tokComma) {
			if err := p.parsePartitionSpec(true); err != nil {
				return nil, err
			}
		}
		p.match(kwPURGE)

	case kwSET:
		if err := p.parseAlterTableSetWithOptionalPart(false); err != nil {
			return nil, err
		}

	case kwUNSET:
		p.advance()
		if _, err := p.expect(kwTBLPROPERTIES); err != nil {
			return nil, err
		}
		if p.match(kwIF) {
			if _, err := p.expect(kwEXISTS); err != nil {
				return nil, err
			}
		}
		if err := p.parseTablePropertyKeyList(); err != nil {
			return nil, err
		}

	case kwALTER, kwCHANGE:
		cpCol := p.save()
		// Try alterTableAlterColumn first, then hiveChangeColumn (if CHANGE).
		if err := p.parseAlterColumnSpecListTail(); err == nil && p.isStatementEnd() {
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		p.restore(cpCol)
		if p.cur().Kind == kwCHANGE {
			if err := p.parseHiveChangeColumnTail(); err != nil {
				return nil, err
			}
			return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
		}
		return nil, p.errorf("invalid ALTER TABLE ALTER COLUMN clause")

	case kwREPLACE:
		if err := p.parseHiveReplaceColumnsTail(); err != nil {
			return nil, err
		}
		return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil

	case kwRECOVER:
		p.advance()
		if _, err := p.expect(kwPARTITIONS); err != nil {
			return nil, err
		}

	default:
		return nil, p.errorf("unexpected token %q in ALTER TABLE", p.cur().Text)
	}

	return &ParsedStmt{Kind: StmtAlterTable, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}

func (p *Parser) parseAlterTableSetWithOptionalPart(hasPartition bool) error {
	if _, err := p.expect(kwSET); err != nil {
		return err
	}
	switch p.cur().Kind {
	case kwTBLPROPERTIES:
		if hasPartition {
			return p.errorf("SET TBLPROPERTIES is not allowed after PARTITION in ALTER TABLE")
		}
		p.advance()
		return p.parseTablePropertyList()
	case kwSERDE:
		p.advance()
		if err := p.parseStringLit(); err != nil {
			return err
		}
		if p.match(kwWITH) {
			if _, err := p.expect(kwSERDEPROPERTIES); err != nil {
				return err
			}
			return p.parsePropertyList()
		}
		return nil
	case kwSERDEPROPERTIES:
		p.advance()
		return p.parsePropertyList()
	case kwLOCATION:
		return p.parseLocationSpec()
	default:
		return p.errorf("unexpected token %q after ALTER TABLE ... SET", p.cur().Text)
	}
}

func (p *Parser) parseAlterColumnSpecListTail() error {
	if !p.match(kwALTER, kwCHANGE) {
		return p.errorf("expected ALTER or CHANGE")
	}
	if p.cur().Kind == kwCOLUMN {
		cp := p.save()
		p.advance()
		if err := p.parseAlterColumnSpec(); err == nil && p.isStatementEnd() {
			return nil
		}
		p.restore(cp)
	}
	return p.parseAlterColumnSpec()
}

func (p *Parser) parseAlterColumnSpec() error {
	if _, err := p.parseMultipartIdentifier(); err != nil {
		return err
	}
	switch p.cur().Kind {
	case kwTYPE:
		p.advance()
		return p.parseDataType()
	case kwCOMMENT:
		return p.parseCommentSpec()
	case kwFIRST, kwAFTER:
		return p.parseColPosition()

	case kwSET:
		p.advance()
		if p.cur().Kind == kwDEFAULT {
			return p.parseDefaultExpression()
		}
		if !p.matchNot() {
			return p.errorf("expected NOT NULL or DEFAULT after SET")
		}
		_, err := p.expect(kwNULL)
		return err
	case kwDROP:
		p.advance()
		if p.match(kwDEFAULT) {
			return nil
		}
		if !p.matchNot() {
			return p.errorf("expected NOT NULL or DEFAULT after DROP")
		}
		_, err := p.expect(kwNULL)
		return err
	}
	return p.errorf("expected TYPE, COMMENT, FIRST, AFTER, SET, or DROP in ALTER COLUMN specification, got %q", p.cur().Text)
}

func (p *Parser) parseHiveChangeColumnTail() error {
	if _, err := p.expect(kwCHANGE); err != nil {
		return err
	}
	if p.cur().Kind == kwCOLUMN {
		cp := p.save()
		p.advance()
		if err := p.parseHiveChangeColumnBody(); err == nil && p.isStatementEnd() {
			return nil
		}
		p.restore(cp)
	}
	return p.parseHiveChangeColumnBody()
}

func (p *Parser) parseHiveChangeColumnBody() error {
	oldCol, err := p.parseMultipartIdentifier()
	if err != nil {
		return err
	}
	newCol, err := p.parseErrorCapturingIdentifier()
	if err != nil {
		return err
	}
	// Spark v4.0.5 AstBuilder.visitHiveChangeColumn rejects column renaming
	// (newCol must match the leaf name of oldCol, ignoring dots inside backticks).
	parts := splitMultipartIdent(oldCol)
	leaf := parts[len(parts)-1]
	if exactIdentName(leaf) != exactIdentName(newCol) {
		return p.errorf("ALTER TABLE CHANGE COLUMN cannot rename column %q to %q", oldCol, newCol)
	}
	if err := p.parseDataType(); err != nil {
		return err
	}
	if p.cur().Kind == kwCOMMENT {
		if err := p.parseCommentSpec(); err != nil {
			return err
		}
	}
	if p.cur().Kind == kwFIRST || p.cur().Kind == kwAFTER {
		return p.parseColPosition()
	}
	return nil
}

func (p *Parser) parseHiveReplaceColumnsTail() error {
	if _, err := p.expect(kwREPLACE); err != nil {
		return err
	}
	if _, err := p.expect(kwCOLUMNS); err != nil {
		return err
	}
	if _, err := p.expect(tokLParen); err != nil {
		return err
	}
	// Spark v4.0.5 AstBuilder.visitHiveReplaceColumns rejects nested column
	// names, NOT NULL, DEFAULT, and column positions (FIRST/AFTER), accepting
	// only simple column name + dataType + optional COMMENT.
	for {
		if _, err := p.parseErrorCapturingIdentifier(); err != nil {
			return err
		}
		if p.cur().Kind == tokDot {
			return p.errorf("nested column names are not supported in REPLACE COLUMNS")
		}
		if err := p.parseTableSchemaDataType(); err != nil {
			return err
		}
		if p.cur().Kind == kwCOMMENT {
			if err := p.parseCommentSpec(); err != nil {
				return err
			}
		}
		if !p.match(tokComma) {
			break
		}
	}
	_, err := p.expect(tokRParen)
	return err
}

// Spark 3.5.3 SqlBaseParser.g4: dropNamespace, dropTable, dropView,
// dropFunction and dropIndex.
func (p *Parser) parseDropStatement() (Statement, error) {
	start := p.advance().Start
	var kind StmtKind
	switch {
	case p.matchNamespace():
		kind = StmtDropNamespace
	case p.match(kwTABLE):
		kind = StmtDropTable
	case p.match(kwVIEW):
		kind = StmtDropView
	case p.cur().Kind == kwINDEX:
		return p.parseDropIndex(start)
	default:
		p.match(kwTEMPORARY)
		if _, err := p.expect(kwFUNCTION); err != nil {
			return nil, err
		}
		kind = StmtDropFunction
	}
	p.matchIfExists()
	target, parts, loc, _, err := p.parseIdentifierReferenceParts()
	if err != nil {
		return nil, err
	}
	switch kind {
	case StmtDropTable:
		p.match(kwPURGE)
	case StmtDropNamespace:
		p.match(kwCASCADE, kwRESTRICT)
	}
	stmt := p.stmtFrom(start, kind, "", target)
	stmt.Object = parts
	stmt.TargetLoc = loc
	return stmt, nil
}

func (p *Parser) parseDropIndex(start int) (Statement, error) {
	if _, err := p.expect(kwINDEX); err != nil {
		return nil, err
	}
	p.matchIfExists()
	target, err := p.parseIdentifier()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(kwON); err != nil {
		return nil, err
	}
	if p.cur().Kind == kwTABLE && p.peek(1).Kind != tokDot && p.peek(1).Kind != tokEOF && p.peek(1).Kind != tokSemicolon {
		p.advance()
	}
	if _, err := p.parseIdentifierReference(); err != nil {
		return nil, err
	}
	return p.stmtFrom(start, StmtDropIndex, "", target), nil
}
func (p *Parser) parseCreateIndex() (Statement, error) {
	start := p.cur().Start
	if _, err := p.expect(kwCREATE); err != nil {
		return nil, err
	}
	if _, err := p.expect(kwINDEX); err != nil {
		return nil, err
	}
	p.matchIfNotExists()
	target, err := p.parseIdentifier()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(kwON); err != nil {
		return nil, err
	}
	if p.cur().Kind == kwTABLE && p.peek(1).Kind != tokDot && p.peek(1).Kind != tokLParen && p.peek(1).Kind != kwUSING && p.peek(1).Kind != tokEOF && p.peek(1).Kind != tokSemicolon {
		p.advance()
	}
	if p.cur().Kind == kwIDENTIFIER && p.peek(1).Kind == tokLParen {
		closeOff := p.matchingCloseOffset(1)
		if closeOff > 0 && p.peek(closeOff+1).Kind != tokLParen && p.peek(closeOff+1).Kind != kwUSING {
			// The workspace reads ON identifier (a) as a table and its column.
			if _, err := p.parseIdentifierReference(); err != nil {
				return nil, err
			}
			return p.stmtFrom(start, StmtCreateIndex, "", target), nil
		} else if _, err := p.parseIdentifierReference(); err != nil {
			return nil, err
		}
	} else if _, err := p.parseIdentifierReference(); err != nil {
		return nil, err
	}
	if p.match(kwUSING) {
		if _, err := p.parseIdentifier(); err != nil {
			return nil, err
		}
	}
	if _, err := p.expect(tokLParen); err != nil {
		return nil, err
	}
	for {
		if _, err := p.parseMultipartIdentifier(); err != nil {
			return nil, err
		}
		if p.match(kwOPTIONS) {
			if err := p.parsePropertyList(); err != nil {
				return nil, err
			}
		}
		if !p.match(tokComma) {
			break
		}
	}
	if _, err := p.expect(tokRParen); err != nil {
		return nil, err
	}
	if p.match(kwOPTIONS) {
		if err := p.parsePropertyList(); err != nil {
			return nil, err
		}
	}
	return &ParsedStmt{Kind: StmtCreateIndex, Target: target, Loc: Loc{Start: start, End: p.prevEnd()}}, nil
}
