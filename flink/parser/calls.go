package parser

// FunctionParameterList, AddArg0 and AddArg in Parser.jj. A query is
// permitted in the first position and must use the same CTE scope.
func (p *parser) arguments() error {
	if err := p.expect("("); err != nil {
		return err
	}
	if p.match(")") {
		return nil
	}
	if p.match("*") {
		return p.expect(")")
	}
	p.match("ALL", "DISTINCT")
	for first := true; ; first = false {
		if p.cur().identifier() && p.next().text == "=>" {
			p.i += 2
		}
		switch {
		case p.match("DEFAULT"):
		case first && p.queryStart():
			if err := p.query(); err != nil {
				return err
			}
		default:
			if err := p.expr(); err != nil {
				return err
			}
		}
		if !p.match(",") {
			return p.expect(")")
		}
	}
}

func (p *parser) call() error {
	if err := p.arguments(); err != nil {
		return err
	}
	return p.functionSuffix()
}

// POSITION uses an atomic first argument so IN remains a separator.
func (p *parser) position() error {
	if err := p.expect("("); err != nil {
		return err
	}
	if err := p.atom(); err != nil {
		return err
	}
	if err := p.expect("IN"); err != nil {
		return err
	}
	if err := p.expr(); err != nil {
		return err
	}
	if p.match("FROM") {
		if err := p.expr(); err != nil {
			return err
		}
	}
	return p.expect(")")
}

func (p *parser) overlay() error {
	for _, sep := range []string{"(", "PLACING", "FROM"} {
		if err := p.expect(sep); err != nil {
			return err
		}
		if err := p.expr(); err != nil {
			return err
		}
	}
	if p.match("FOR") {
		if err := p.expr(); err != nil {
			return err
		}
	}
	return p.expect(")")
}
