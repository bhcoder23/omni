package parser

// MatchRecognize and PatternExpression in Flink 1.20.1 Parser.jj.
func (p *parser) pattern() error {
	if err := p.expect("("); err != nil {
		return err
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
	if p.match("MEASURES") {
		for {
			if err := p.expr(); err != nil {
				return err
			}
			if err := p.expect("AS"); err != nil {
				return err
			}
			if _, err := p.ident(); err != nil {
				return err
			}
			if !p.match(",") {
				break
			}
		}
	}
	if p.match("ONE", "ALL") {
		rows := "ROW"
		if p.toks[p.i-1].key() == "ALL" {
			rows = "ROWS"
		}
		if err := p.words(rows, "PER", "MATCH"); err != nil {
			return err
		}
	}
	if p.match("AFTER") {
		if err := p.words("MATCH", "SKIP"); err != nil {
			return err
		}
		if p.match("PAST") {
			if err := p.words("LAST", "ROW"); err != nil {
				return err
			}
		} else {
			if err := p.expect("TO"); err != nil {
				return err
			}
			if p.match("NEXT") {
				if err := p.expect("ROW"); err != nil {
					return err
				}
			} else {
				p.match("FIRST", "LAST")
				if _, err := p.ident(); err != nil {
					return err
				}
			}
		}
	}
	if err := p.words("PATTERN", "("); err != nil {
		return err
	}
	p.match("^")
	if err := p.patternExpr(); err != nil {
		return err
	}
	p.match("$")
	if err := p.expect(")"); err != nil {
		return err
	}
	if p.match("WITHIN") {
		// WITHIN takes IntervalLiteral, not IntervalLiteralOrExpression.
		if err := p.expect("INTERVAL"); err != nil {
			return err
		}
		p.match("+", "-")
		if err := p.literal(); err != nil {
			return err
		}
		if err := p.intervalQualifier(); err != nil {
			return err
		}
	}
	if p.match("SUBSET") {
		for {
			if _, err := p.ident(); err != nil {
				return err
			}
			if err := p.expect("="); err != nil {
				return err
			}
			if err := p.columns(); err != nil {
				return err
			}
			if !p.match(",") {
				break
			}
		}
	}
	if err := p.expect("DEFINE"); err != nil {
		return err
	}
	for {
		if _, err := p.ident(); err != nil {
			return err
		}
		if err := p.expect("AS"); err != nil {
			return err
		}
		if err := p.expr(); err != nil {
			return err
		}
		if !p.match(",") {
			break
		}
	}
	return p.expect(")")
}

func (p *parser) patternExpr() error {
	if err := p.enterNesting(); err != nil {
		return err
	}
	defer p.leaveNesting()
	for {
		switch {
		case p.match("{"):
			if err := p.expect("-"); err != nil {
				return err
			}
			if err := p.patternExpr(); err != nil {
				return err
			}
			if err := p.words("-", "}"); err != nil {
				return err
			}
		case p.match("PERMUTE"):
			if err := p.expect("("); err != nil {
				return err
			}
			for {
				if err := p.patternExpr(); err != nil {
					return err
				}
				if !p.match(",") {
					break
				}
			}
			if err := p.expect(")"); err != nil {
				return err
			}
		case p.match("("):
			if err := p.patternExpr(); err != nil {
				return err
			}
			if err := p.expect(")"); err != nil {
				return err
			}
		case p.cur().key() == "$":
			return p.err("expected pattern before end anchor")
		default:
			if _, err := p.ident(); err != nil {
				return err
			}
		}
		if p.match("*", "+", "?") {
			p.match("?")
		} else if p.next().text != "-" && p.match("{") {
			lower := p.cur().kind == 'n'
			if lower {
				p.i++
			}
			if p.match(",") {
				if p.cur().kind == 'n' {
					p.i++
				} else if !lower {
					return p.err("expected repetition count")
				}
			} else if !lower {
				return p.err("expected repetition count")
			}
			if err := p.expect("}"); err != nil {
				return err
			}
			p.match("?")
		}
		if p.cur().text == "-" || p.cur().text == ")" || p.cur().text == "," || p.cur().text == "$" {
			return nil
		}
		p.match("|")
	}
}
