package parser

// AddGroupingElement in Parser.jj. Only GROUPING SETS recursively
// contains grouping elements. ROLLUP and CUBE take expression lists.
func (p *parser) groupingElements() error {
	if err := p.enterNesting(); err != nil {
		return err
	}
	defer p.leaveNesting()
	for {
		switch {
		case p.next().key() == "SETS" && p.match("GROUPING"):
			if err := p.words("SETS", "("); err != nil {
				return err
			}
			if err := p.groupingElements(); err != nil {
				return err
			}
			if err := p.expect(")"); err != nil {
				return err
			}
		case p.match("ROLLUP", "CUBE"):
			if err := p.expect("("); err != nil {
				return err
			}
			if err := p.list(false); err != nil {
				return err
			}
			if err := p.expect(")"); err != nil {
				return err
			}
		case p.cur().text == "(" && p.next().text == ")":
			p.i += 2
		default:
			if err := p.expr(); err != nil {
				return err
			}
		}
		if !p.match(",") {
			return nil
		}
	}
}

func (p *parser) columnOrList() error {
	if p.cur().text == "(" {
		return p.columns()
	}
	_, err := p.ident()
	return err
}

func (p *parser) pivotAxis() error {
	if err := p.expect("FOR"); err != nil {
		return err
	}
	if err := p.columnOrList(); err != nil {
		return err
	}
	return p.words("IN", "(")
}

// Pivot values are expressions with optional names. Unpivot reverses
// those roles and requires at least one source column.
func (p *parser) pivot() error {
	if err := p.expect("("); err != nil {
		return err
	}
	for {
		if !p.match("COUNT", "SUM", "AVG", "MIN", "MAX") {
			if _, err := p.path(); err != nil {
				return err
			}
		}
		if err := p.call(); err != nil {
			return err
		}
		if err := p.alias(); err != nil {
			return err
		}
		if !p.match(",") {
			break
		}
	}
	if err := p.pivotAxis(); err != nil {
		return err
	}
	if p.cur().text != ")" {
		for {
			if err := p.expr(); err != nil {
				return err
			}
			if err := p.alias(); err != nil {
				return err
			}
			if !p.match(",") {
				break
			}
		}
	}
	return p.words(")", ")")
}

func (p *parser) unpivot() error {
	if p.match("INCLUDE", "EXCLUDE") {
		if err := p.expect("NULLS"); err != nil {
			return err
		}
	}
	if err := p.expect("("); err != nil {
		return err
	}
	if err := p.columnOrList(); err != nil {
		return err
	}
	if err := p.pivotAxis(); err != nil {
		return err
	}
	for {
		if err := p.columnOrList(); err != nil {
			return err
		}
		if p.match("AS") {
			if err := p.expr(); err != nil {
				return err
			}
		}
		if !p.match(",") {
			break
		}
	}
	return p.words(")", ")")
}
