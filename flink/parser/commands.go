package parser

func (p *parser) targetAlias() error {
	if !p.match("AS") && !p.cur().identifier() {
		return nil
	}
	alias, err := p.ident()
	if err == nil {
		p.names[len(p.names)-1].Alias = alias
	}
	return err
}

// SqlDelete and SqlUpdate (Parser.jj) allow an alias and a WHERE
// expression. A subquery on either side keeps its own read occurrences.
func (p *parser) modify(kind string) error {
	if kind == "DELETE" {
		if err := p.expect("FROM"); err != nil {
			return err
		}
	}
	if err := p.name(true); err != nil {
		return err
	}
	if p.cur().kind == 'h' {
		if err := p.hint(); err != nil {
			return err
		}
	}
	if p.cur().key() != "SET" {
		if err := p.targetAlias(); err != nil {
			return err
		}
	}
	if kind == "UPDATE" {
		if err := p.assignments(false); err != nil {
			return err
		}
	}
	if p.match("WHERE") {
		return p.expr()
	}
	return nil
}

func (p *parser) literal() error {
	if p.cur().kind != 's' {
		return p.err("expected quoted string")
	}
	p.i++
	return nil
}

// SqlUseDatabase, SqlSet, SqlReset and metadata commands from parserImpls.ftl.
// Metadata names are distinct from relations read by a query.
func (p *parser) command(s *Statement) error {
	var table bool
	s.Kind = p.cur().key()
	p.i++
	switch s.Kind {
	case "BEGIN":
		return p.words("STATEMENT", "SET")
	case "END":
		return nil
	case "ADD", "REMOVE":
		if err := p.expect("JAR"); err != nil {
			return err
		}
		return p.literal()
	case "ANALYZE":
		return p.analyze(s)
	case "SET", "RESET":
		if p.cur().kind != 's' {
			return nil
		}
		p.i++
		if s.Kind == "RESET" {
			return nil
		}
		if err := p.expect("="); err != nil {
			return err
		}
		return p.literal()
	case "MERGE":
		return p.merge(s)
	case "CALL":
		parts, err := p.path()
		if err != nil {
			return err
		}
		s.Object = parts
		if err := p.expect("("); err != nil {
			return err
		}
		if p.match(")") {
			return nil
		}
		for {
			if p.cur().identifier() && p.toks[p.i+1].text == "=>" {
				p.i += 2
			}
			if err := p.expr(); err != nil {
				return err
			}
			if !p.match(",") {
				break
			}
		}
		return p.expect(")")
	case "TRUNCATE":
		if err := p.expect("TABLE"); err != nil {
			return err
		}
		return p.name(true)
	case "ALTER":
		return p.alter(s)
	case "DELETE", "UPDATE":
		return p.modify(s.Kind)
	case "USE":
		if p.match("CATALOG") {
			s.Kind = "USE_CATALOG"
			id, err := p.ident()
			if err != nil {
				return err
			}
			s.Object = []string{id}
			return nil
		}
	case "DROP":
		temporary := p.match("TEMPORARY")
		s.Temporary = temporary
		if !p.match("TABLE", "VIEW", "FUNCTION") && (temporary || !p.match("DATABASE", "CATALOG")) {
			return p.err("expected object type")
		}
		s.Kind += "_" + p.toks[p.i-1].key()
		if p.next().key() == "EXISTS" && p.match("IF") {
			if err := p.expect("EXISTS"); err != nil {
				return err
			}
		}
	case "DESCRIBE", "DESC":
		if s.Kind == "DESCRIBE" && (p.cur().key() == "SELECT" || p.cur().key() == "WITH") {
			return p.query()
		}
		if p.match("CATALOG") {
			p.match("EXTENDED")
			id, err := p.ident()
			if err != nil {
				return err
			}
			s.Object = []string{id}
			return nil
		}
		if p.match("DATABASE") {
			p.match("EXTENDED")
		} else {
			table = s.Kind == "DESCRIBE" && p.match("TABLE")
			if !table {
				p.match("EXTENDED")
			}
			if err := p.name(false); err != nil {
				return err
			}
			s.Object = p.names[len(p.names)-1].Parts
			if table && p.cur().identifier() {
				_, err := p.path()
				return err
			}
			return nil
		}
	case "SHOW":
		switch {
		case p.match("CREATE"):
			if !p.match("TABLE", "VIEW", "CATALOG") {
				return p.err("expected TABLE, VIEW or CATALOG")
			}
			table = p.toks[p.i-1].key() != "CATALOG"
		case p.match("CURRENT"):
			if !p.match("DATABASE", "CATALOG") {
				return p.err("expected DATABASE or CATALOG")
			}
			return nil
		case p.match("COLUMNS"):
			table = true
			if !p.match("FROM", "IN") {
				return p.err("expected FROM or IN")
			}
		case p.match("PARTITIONS"):
			if err := p.name(false); err != nil {
				return err
			}
			s.Object = p.names[len(p.names)-1].Parts
			if p.match("PARTITION") {
				return p.properties(false)
			}
			return nil
		case p.match("USER"):
			if err := p.expect("FUNCTIONS"); err != nil {
				return err
			}
			if !p.match("FROM", "IN") {
				return p.like()
			}
		case p.match("VIEWS", "CATALOGS", "JARS", "MODULES"):
			return nil
		case p.match("TABLES", "PROCEDURES", "FUNCTIONS"):
			if !p.match("FROM", "IN") {
				return p.like()
			}
		case p.match("DATABASES"):
			return p.like()
		default:
			return p.err("unsupported SHOW command")
		}
	default:
		return p.err("unsupported command")
	}
	start := p.cur().Start
	parts, err := p.path()
	if err != nil {
		return err
	}
	s.Object = parts
	drop := s.Kind == "DROP_VIEW" || s.Kind == "DROP_TABLE"
	if drop || table {
		p.names = append(p.names, NameRef{Loc: Loc{start, p.end()}, Parts: parts, Write: drop})
	}
	if s.Kind == "SHOW" {
		return p.like()
	}
	if s.Kind == "DROP_DATABASE" {
		p.match("CASCADE", "RESTRICT")
	}
	return nil
}

func (p *parser) like() error {
	neg := p.match("NOT")
	if p.match("LIKE") {
		return p.literal()
	}
	if neg {
		return p.err("expected LIKE")
	}
	return nil
}

func (p *parser) isCommand() bool {
	switch p.cur().key() {
	case "BEGIN", "END", "ADD", "REMOVE", "ANALYZE", "MERGE", "CALL", "ALTER", "TRUNCATE", "SET", "RESET", "USE", "DELETE", "UPDATE", "SHOW", "DESCRIBE", "DESC", "DROP":
		return true
	}
	return false
}

func (p *parser) assignments(qualified bool) error {
	if err := p.expect("SET"); err != nil {
		return err
	}
	for {
		if qualified {
			if _, err := p.path(); err != nil {
				return err
			}
		} else if _, err := p.ident(); err != nil {
			return err
		}
		if err := p.expect("="); err != nil {
			return err
		}
		if err := p.expr(); err != nil {
			return err
		}
		if !p.match(",") {
			return nil
		}
	}
}

// SqlMerge permits one update followed by an optional insert, or one insert.
func (p *parser) merge(s *Statement) error {
	if err := p.expect("INTO"); err != nil {
		return err
	}
	if err := p.name(true); err != nil {
		return err
	}
	if err := p.targetAlias(); err != nil {
		return err
	}
	if err := p.expect("USING"); err != nil {
		return err
	}
	if err := p.relation(); err != nil {
		return err
	}
	if err := p.expect("ON"); err != nil {
		return err
	}
	if err := p.expr(); err != nil {
		return err
	}
	if err := p.expect("WHEN"); err != nil {
		return err
	}
	if p.match("MATCHED") {
		if err := p.expect("THEN"); err != nil {
			return err
		}
		if err := p.expect("UPDATE"); err != nil {
			return err
		}
		s.MergeActions = append(s.MergeActions, "UPDATE")
		if err := p.assignments(true); err != nil {
			return err
		}
		if !p.match("WHEN") {
			return nil
		}
	}
	for _, k := range []string{"NOT", "MATCHED", "THEN", "INSERT"} {
		if err := p.expect(k); err != nil {
			return err
		}
	}
	s.MergeActions = append(s.MergeActions, "INSERT")
	if p.cur().text == "(" && p.toks[p.i+1].key() != "VALUES" {
		if err := p.columns(); err != nil {
			return err
		}
	}
	wrapped := p.match("(")
	if err := p.expect("VALUES"); err != nil {
		return err
	}
	if err := p.valueRow(); err != nil {
		return err
	}
	if wrapped {
		return p.expect(")")
	}
	return nil
}

func (p *parser) values() error {
	for {
		if err := p.valueRow(); err != nil {
			return err
		}
		if !p.match(",") {
			return nil
		}
	}
}

func (p *parser) valueRow() error {
	if !p.match("(") {
		return p.expr()
	}
	for {
		if !p.match("DEFAULT") {
			if err := p.expr(); err != nil {
				return err
			}
		}
		if !p.match(",") {
			return p.expect(")")
		}
	}
}

// SqlRichExplain accepts PLAN FOR or a list of distinct explain details.
func (p *parser) explainOptions() error {
	if p.match("PLAN") {
		return p.expect("FOR")
	}
	seen := map[string]bool{}
	for {
		detail := p.cur().key()
		if seen[detail] {
			return p.err("duplicate EXPLAIN detail")
		}
		if !p.match("ESTIMATED_COST", "CHANGELOG_MODE", "JSON_EXECUTION_PLAN", "PLAN_ADVICE") {
			if len(seen) == 0 {
				return nil
			}
			return p.err("expected EXPLAIN detail")
		}
		seen[detail] = true
		if !p.match(",") {
			return nil
		}
	}
}
