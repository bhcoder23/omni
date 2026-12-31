package parser

// WindowSpecification and WindowRange in Flink 1.20.1 Parser.jj.
func (p *parser) window() error {
	if err := p.expect("("); err != nil {
		return err
	}
	if p.cur().identifier() {
		p.i++
	}
	if p.match("PARTITION") {
		if err := p.expect("BY"); err != nil {
			return err
		}
		if err := p.list(false); err != nil {
			return err
		}
	}
	if p.match("ORDER") {
		if err := p.expect("BY"); err != nil {
			return err
		}
		if err := p.order(); err != nil {
			return err
		}
	}
	if p.match("ROWS", "RANGE") {
		between := p.match("BETWEEN")
		if err := p.bound(); err != nil {
			return err
		}
		if between {
			if err := p.expect("AND"); err != nil {
				return err
			}
			if err := p.bound(); err != nil {
				return err
			}
		}
	}
	return p.expect(")")
}

func (p *parser) bound() error {
	if p.match("CURRENT") {
		return p.expect("ROW")
	}
	if !p.match("UNBOUNDED") {
		prev := p.inBound
		p.inBound = true
		defer func() { p.inBound = prev }()
		if err := p.expr(); err != nil {
			return err
		}
	}
	if !p.match("PRECEDING", "FOLLOWING") {
		return p.err("expected PRECEDING or FOLLOWING")
	}
	return nil
}

func (p *parser) functionSuffix() error {
	if p.next().key() == "NULLS" && p.match("IGNORE", "RESPECT") {
		p.i++
	}
	if p.match("WITHIN") {
		for _, key := range []string{"GROUP", "(", "ORDER", "BY"} {
			if err := p.expect(key); err != nil {
				return err
			}
		}
		if err := p.order(); err != nil {
			return err
		}
		if err := p.expect(")"); err != nil {
			return err
		}
	}
	if p.match("FILTER") {
		if err := p.expect("("); err != nil {
			return err
		}
		if err := p.expect("WHERE"); err != nil {
			return err
		}
		if err := p.expr(); err != nil {
			return err
		}
		if err := p.expect(")"); err != nil {
			return err
		}
	}
	if p.match("OVER") {
		if p.cur().text == "(" {
			return p.window()
		}
		_, err := p.ident()
		return err
	}
	return nil
}
