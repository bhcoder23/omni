package parser

func (p *parser) queryStart() bool {
	switch p.cur().key() {
	case "SELECT", "WITH", "TABLE", "VALUES":
		return true
	}
	return false
}

func (p *parser) rowCount() error {
	if p.match("?") {
		return nil
	}
	if p.cur().kind != 'n' {
		return p.err("expected row count")
	}
	p.i++
	return nil
}

// Query and WithList (Parser.jj). Each CTE becomes visible after its
// body. An inner query can shadow the same name without losing the outer one.
func (p *parser) query() error {
	if p.inBound {
		return p.err("subquery in window frame bound")
	}
	if err := p.enterNesting(); err != nil {
		return err
	}
	defer p.leaveNesting()
	if p.match("WITH") {
		var added []string
		defer func() {
			for _, s := range added {
				p.scope[s]--
			}
		}()
		for {
			name, err := p.ident()
			if err != nil {
				return err
			}
			if p.cur().text == "(" {
				if err := p.columns(); err != nil {
					return err
				}
			}
			if err := p.expect("AS"); err != nil {
				return err
			}
			if err := p.subquery(); err != nil {
				return err
			}
			p.scope[name]++
			added = append(added, name)
			if !p.match(",") {
				break
			}
		}
	}
	for {
		switch {
		case p.cur().text == "(":
			if err := p.subquery(); err != nil {
				return err
			}
		case p.match("VALUES"):
			if err := p.values(); err != nil {
				return err
			}
		case p.match("TABLE"):
			if err := p.name(false); err != nil {
				return err
			}
		default:
			if err := p.selectQuery(); err != nil {
				return err
			}
		}
		if !p.match("UNION", "INTERSECT", "EXCEPT") {
			break
		}
		p.match("ALL", "DISTINCT")
	}
	if p.match("ORDER") {
		if err := p.expect("BY"); err != nil {
			return err
		}
		if err := p.order(); err != nil {
			return err
		}
	}
	limit := p.match("LIMIT")
	if limit && !p.match("ALL") {
		if err := p.rowCount(); err != nil {
			return err
		}
	}
	if p.match("OFFSET") {
		if err := p.rowCount(); err != nil {
			return err
		}
		p.match("ROW", "ROWS")
	}
	if !limit && p.match("FETCH") {
		if !p.match("FIRST", "NEXT") {
			return p.err("expected FIRST or NEXT")
		}
		if err := p.rowCount(); err != nil {
			return err
		}
		if !p.match("ROW", "ROWS") {
			return p.err("expected ROW or ROWS")
		}
		return p.expect("ONLY")
	}
	return nil
}

func (p *parser) subquery() error {
	if err := p.expect("("); err != nil {
		return err
	}
	if err := p.query(); err != nil {
		return err
	}
	return p.expect(")")
}

func (p *parser) selectQuery() error {
	if err := p.expect("SELECT"); err != nil {
		return err
	}
	if p.cur().kind == 'h' {
		if err := p.hint(); err != nil {
			return err
		}
	}
	p.match("ALL", "DISTINCT")
	if err := p.list(true); err != nil {
		return err
	}
	if !p.match("FROM") {
		return nil
	}
	if err := p.relation(); err != nil {
		return err
	}
	for {
		if p.match(",") {
			if err := p.relation(); err != nil {
				return err
			}
			continue
		}
		natural := p.match("NATURAL")
		if p.match("LEFT", "RIGHT", "FULL") {
			p.match("OUTER")
		} else if !p.match("INNER", "CROSS") && !natural && p.cur().key() != "JOIN" {
			break
		}
		if err := p.expect("JOIN"); err != nil {
			return err
		}
		if err := p.relation(); err != nil {
			return err
		}
		if p.match("ON") {
			if err := p.expr(); err != nil {
				return err
			}
		} else if p.match("USING") {
			if err := p.columns(); err != nil {
				return err
			}
		}
	}
	if p.match("WHERE") {
		if err := p.expr(); err != nil {
			return err
		}
	}
	if p.match("GROUP") {
		if err := p.expect("BY"); err != nil {
			return err
		}
		p.match("DISTINCT", "ALL")
		if err := p.groupingElements(); err != nil {
			return err
		}
	}
	if p.match("HAVING") {
		if err := p.expr(); err != nil {
			return err
		}
	}
	if p.match("WINDOW") {
		for {
			if _, err := p.ident(); err != nil {
				return err
			}
			if err := p.expect("AS"); err != nil {
				return err
			}
			if err := p.window(); err != nil {
				return err
			}
			if !p.match(",") {
				break
			}
		}
	}
	return nil
}

func (p *parser) alias() error {
	if p.match("AS") || p.cur().identifier() && p.cur().key() != "OFFSET" {
		_, err := p.ident()
		return err
	}
	return nil
}

// TableRef3, Snapshot and collection table expressions.
func (p *parser) relation() error {
	ref := -1
	lateral := p.match("LATERAL")
	matchable := p.cur().key() != "UNNEST" && p.cur().key() != "TABLE"
	switch {
	case p.match("UNNEST"):
		if err := p.group(); err != nil {
			return err
		}
		if p.match("WITH") {
			if err := p.expect("ORDINALITY"); err != nil {
				return err
			}
		}
	case p.cur().text == "(":
		if err := p.subquery(); err != nil {
			return err
		}
	case p.match("TABLE"):
		if err := p.windowTable(); err != nil {
			return err
		}
	default:
		if lateral {
			return p.err("expected derived table after LATERAL")
		}
		first := len(p.names)
		if err := p.name(false); err != nil {
			return err
		}
		if len(p.names) > first {
			ref = first
		}
		if p.cur().kind == 'h' {
			if err := p.hint(); err != nil {
				return err
			}
		}
		if p.match("FOR") {
			for _, k := range []string{"SYSTEM_TIME", "AS", "OF"} {
				if err := p.expect(k); err != nil {
					return err
				}
			}
			if err := p.expr(); err != nil {
				return err
			}
		}
	}
	if matchable && p.match("MATCH_RECOGNIZE") {
		if err := p.pattern(); err != nil {
			return err
		}
	}
	if p.match("PIVOT") {
		if err := p.pivot(); err != nil {
			return err
		}
		ref = -1
	}
	if p.match("UNPIVOT") {
		if err := p.unpivot(); err != nil {
			return err
		}
		ref = -1
	}
	if p.match("AS") || p.cur().identifier() && p.cur().key() != "OFFSET" {
		alias, err := p.ident()
		if err != nil {
			return err
		}
		if ref >= 0 {
			p.names[ref].Alias = alias
		}
		if p.cur().text == "(" {
			return p.columns()
		}
	}
	return nil
}

func (p *parser) windowTable() error {
	if err := p.expect("("); err != nil {
		return err
	}
	if !p.match("TUMBLE", "HOP", "CUMULATE", "SESSION") {
		if _, err := p.path(); err != nil {
			return err
		}
		if err := p.arguments(); err != nil {
			return err
		}
		return p.expect(")")
	}
	for _, k := range []string{"(", "TABLE"} {
		if err := p.expect(k); err != nil {
			return err
		}
	}
	if p.cur().text == "(" {
		if err := p.subquery(); err != nil {
			return err
		}
	} else if err := p.name(false); err != nil {
		return err
	}
	if err := p.expect(","); err != nil {
		return err
	}
	if err := p.list(false); err != nil {
		return err
	}
	if err := p.expect(")"); err != nil {
		return err
	}
	return p.expect(")")
}
