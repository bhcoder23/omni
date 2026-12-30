package parser

// ADD separates partitions by juxtaposition, DROP by commas.
func (p *parser) alterPartitions(drop bool) error {
	if p.match("IF") {
		if !drop {
			if err := p.expect("NOT"); err != nil {
				return err
			}
		}
		if err := p.expect("EXISTS"); err != nil {
			return err
		}
	}
	for {
		if err := p.expect("PARTITION"); err != nil {
			return err
		}
		if err := p.properties(false); err != nil {
			return err
		}
		if drop {
			if !p.match(",") {
				return nil
			}
		} else {
			if p.match("WITH") {
				if err := p.properties(true); err != nil {
					return err
				}
			}
			if p.cur().key() != "PARTITION" {
				return nil
			}
		}
	}
}

// SqlAnalyzeTable allows partition keys without a value.
func (p *parser) analyze(s *Statement) error {
	if err := p.expect("TABLE"); err != nil {
		return err
	}
	obj, err := p.path()
	if err != nil {
		return err
	}
	s.Object = obj
	if p.match("PARTITION") {
		if err := p.expect("("); err != nil {
			return err
		}
		for {
			if _, err := p.ident(); err != nil {
				return err
			}
			if p.match("=") {
				if p.cur().kind != 's' && p.cur().kind != 'n' {
					return p.err("expected partition value")
				}
				p.i++
			}
			if !p.match(",") {
				break
			}
		}
		if err := p.expect(")"); err != nil {
			return err
		}
	}
	if err := p.words("COMPUTE", "STATISTICS"); err != nil {
		return err
	}
	if !p.match("FOR") {
		return nil
	}
	all := p.match("ALL")
	if err := p.expect("COLUMNS"); err != nil || all {
		return err
	}
	for {
		if _, err := p.ident(); err != nil {
			return err
		}
		if !p.match(",") {
			return nil
		}
	}
}
