package parser

import "strings"

func (p *parser) list(aliases bool) error {
	for {
		if !aliases || !p.match("*") {
			if err := p.expr(); err != nil {
				return err
			}
		}
		if aliases {
			if err := p.alias(); err != nil {
				return err
			}
		}
		if !p.match(",") {
			return nil
		}
	}
}

func (p *parser) order() error {
	for {
		if err := p.expr(); err != nil {
			return err
		}
		p.match("ASC", "DESC")
		if p.match("NULLS") && !p.match("FIRST", "LAST") {
			return p.err("expected FIRST or LAST")
		}
		if !p.match(",") {
			return nil
		}
	}
}

// Expression (Parser.jj). We only retain relation occurrences, so a chain
// of binary operators needs no recursive precedence tree.
func (p *parser) expr() error {
	if err := p.enterNesting(); err != nil {
		return err
	}
	defer p.leaveNesting()
	pattern := false
	for {
		if err := p.atom(); err != nil {
			return err
		}
		for p.cur().text == "[" || p.cur().text == "." {
			if p.match("[") {
				if err := p.expr(); err != nil {
					return err
				}
				if err := p.expect("]"); err != nil {
					return err
				}
			} else {
				p.i++
				if _, err := p.ident(); err != nil {
					return err
				}
				if p.cur().text == "(" {
					if err := p.call(); err != nil {
						return err
					}
				}
			}
		}
		if pattern && p.match("ESCAPE") {
			if err := p.literal(); err != nil {
				return err
			}
		}
		pattern = false
		if p.match("IS") {
			p.match("NOT")
			if p.match("DISTINCT") {
				if err := p.expect("FROM"); err != nil {
					return err
				}
				continue
			}
			if !p.match("NULL", "TRUE", "FALSE", "UNKNOWN") {
				return p.err("expected null or boolean test")
			}
		}
		comparison := p.match("=", "<", ">", "<=", ">=", "<>")
		quantified := comparison && p.match("ANY", "SOME", "ALL")
		if comparison && !quantified {
			continue
		}
		if !quantified && p.match("OVERLAPS", "+", "-", "*", "/", "%", "||", "AND", "OR") {
			continue
		}
		neg := !quantified && p.match("NOT")
		if quantified || p.match("IN") {
			if err := p.group(); err != nil {
				return err
			}
			if p.match("AND", "OR") {
				continue
			}
			return nil
		}
		if p.match("BETWEEN") {
			if err := p.atom(); err != nil {
				return err
			}
			if err := p.expect("AND"); err != nil {
				return err
			}
			continue
		}
		if p.match("LIKE", "ILIKE", "RLIKE") {
			pattern = true
			continue
		}

		if neg {
			return p.err("expected IN, BETWEEN or LIKE")
		}
		return nil
	}
}

func (p *parser) group() error {
	if err := p.expect("("); err != nil {
		return err
	}
	if p.queryStart() {
		if err := p.query(); err != nil {
			return err
		}
	} else {
		if err := p.list(false); err != nil {
			return err
		}
	}
	return p.expect(")")
}

func (p *parser) atom() error {
	if err := p.enterNesting(); err != nil {
		return err
	}
	defer p.leaveNesting()

	for p.match("NOT", "+", "-") {
	}
	switch {
	case p.match("POSITION"):
		return p.position()
	case p.match("OVERLAY"):
		return p.overlay()
	case p.cur().key() == "MAP" && p.next().text == "(":
		p.i += 2
		return p.expect(")")
	case p.match("CURRENT_TIMESTAMP", "CURRENT_DATE", "CURRENT_TIME", "LOCALTIME", "LOCALTIMESTAMP", "CURRENT_USER", "USER", "SESSION_USER", "SYSTEM_USER"):
		if p.cur().text == "(" {
			return p.call()
		}
		return nil
	case p.match("DATE", "TIMESTAMP", "TIME"):
		kind := p.toks[p.i-1].key()
		if p.cur().kind != 's' {
			return p.err("expected datetime literal")
		}
		t := p.cur().text
		if !validDateTime(kind, t[1:len(t)-1]) {
			return p.err("invalid " + kind + " literal")
		}
		p.i++
		return nil
	case p.match("EXISTS", "UNIQUE"):
		if p.cur().text == "(" {
			return p.group()
		}
		return p.atom()
	case p.match("CASE"):
		if p.cur().key() != "WHEN" {
			if err := p.expr(); err != nil {
				return err
			}
		}
		for {
			if err := p.expect("WHEN"); err != nil {
				return err
			}
			if err := p.expr(); err != nil {
				return err
			}
			if err := p.expect("THEN"); err != nil {
				return err
			}
			if err := p.expr(); err != nil {
				return err
			}
			if p.cur().key() != "WHEN" {
				break
			}
		}
		if p.match("ELSE") {
			if err := p.expr(); err != nil {
				return err
			}
		}
		return p.expect("END")
	case p.match("INTERVAL"):
		return p.interval()
	case p.next().text == "[" && p.match("MAP", "ARRAY", "MULTISET"):
		p.i++
		if p.match("]") {
			return nil
		}
		if err := p.list(false); err != nil {
			return err
		}
		return p.expect("]")
	case p.cur().text == "(":
		return p.group()
	case p.cur().key() == "X" && p.next().kind == 's' && p.cur().End == p.next().Start:
		p.i++
		return p.stringConstant(true)
	case p.cur().kind == 's':
		return p.stringConstant(false)
	case p.cur().kind == 'n':
		p.i++
		return nil
	case p.match("NULL", "TRUE", "FALSE", "UNKNOWN", "?"):
		return nil
	case p.match("FLOOR", "CEIL"):
		if err := p.expect("("); err != nil {
			return err
		}
		if err := p.expr(); err != nil {
			return err
		}
		if p.match("TO") && !p.match("YEAR", "MONTH", "QUARTER", "WEEK", "DAY", "HOUR", "MINUTE", "SECOND", "MILLISECOND") {
			return p.err("expected time unit")
		}
		return p.expect(")")
	case p.next().text == "(" && p.match("TIMESTAMPADD", "TIMESTAMPDIFF", "EXTRACT"):
		extract := p.toks[p.i-1].key() == "EXTRACT"
		if err := p.expect("("); err != nil {
			return err
		}
		if !p.match("YEAR", "QUARTER", "MONTH", "WEEK", "DAY", "HOUR", "MINUTE", "SECOND", "MICROSECOND") {
			return p.err("expected time unit")
		}
		if extract {
			if err := p.expect("FROM"); err != nil {
				return err
			}
		} else {
			if err := p.expect(","); err != nil {
				return err
			}
			if err := p.expr(); err != nil {
				return err
			}
			if err := p.expect(","); err != nil {
				return err
			}
		}
		if err := p.expr(); err != nil {
			return err
		}
		return p.expect(")")
	case p.match("SUBSTRING", "TRIM"):
		trim := p.toks[p.i-1].key() == "TRIM"
		if err := p.expect("("); err != nil {
			return err
		}
		direction := trim && p.match("BOTH", "LEADING", "TRAILING")
		if !direction || p.cur().key() != "FROM" {
			if err := p.expr(); err != nil {
				return err
			}
		}
		if p.match("FROM", ",") {
			if err := p.expr(); err != nil {
				return err
			}
			if !trim && p.match("FOR", ",") {
				if err := p.expr(); err != nil {
					return err
				}
			}
		} else if direction {
			return p.err("expected FROM")
		}
		return p.expect(")")
	case p.next().text == "(" && p.match("CAST", "TRY_CAST"):
		if err := p.expect("("); err != nil {
			return err
		}
		if err := p.expr(); err != nil {
			return err
		}
		if err := p.expect("AS"); err != nil {
			return err
		}
		if err := p.dataType(); err != nil {
			return err
		}
		return p.expect(")")
	}
	if (p.cur().key() == "FIRST" || p.cur().key() == "LAST") && p.toks[p.i+1].text == "(" && p.toks[p.i+2].text == ")" {
		return p.err("expected navigation argument")
	}
	builtin := p.match("PERCENTILE_CONT", "PERCENTILE_DISC", "SOME", "GROUPING", "LEFT", "RIGHT", "COUNT", "SUM", "MIN", "MAX", "AVG", "ROW_NUMBER", "RANK", "DENSE_RANK", "FIRST_VALUE", "LAST_VALUE", "LEAD", "LAG", "ABS", "LOWER", "UPPER", "COALESCE", "NULLIF", "MATCH_NUMBER", "PREV", "NEXT", "MOD", "POWER", "CHAR_LENGTH")
	if builtin {
		if p.cur().text != "(" {
			return p.err("expected function arguments")
		}
	} else if _, err := p.ident(); err != nil {
		return err
	}
	for p.match(".") {
		if p.match("*") {
			break
		}
		if _, err := p.ident(); err != nil {
			return err
		}
	}
	if p.cur().text == "(" {
		return p.call()
	}
	return nil
}

// IntervalLiteralOrExpression allows a range only after a quoted value.
func (p *parser) interval() error {
	p.match("+", "-")
	switch {
	case p.cur().kind == 's':
		p.i++
		return p.intervalQualifier()
	case p.match("("):
		if err := p.expr(); err != nil {
			return err
		}
		if err := p.expect(")"); err != nil {
			return err
		}
	case p.cur().kind == 'n':
		p.i++
	default:
		if _, err := p.path(); err != nil {
			return err
		}
	}
	_, err := p.intervalStart()
	return err
}

func (p *parser) intervalStart() (string, error) {
	start := p.cur().key()
	if p.match("YEARS", "MONTHS", "DAYS", "HOURS", "MINUTES", "SECONDS") {
		return start, nil
	}
	if !p.match("YEAR", "MONTH", "DAY", "HOUR", "MINUTE", "SECOND") {
		return "", p.err("expected interval unit")
	}
	return start, p.precision(start == "SECOND")
}

func (p *parser) intervalQualifier() error {
	start, err := p.intervalStart()
	if err != nil {
		return err
	}
	if !p.match("TO") {
		return nil
	}
	switch start {
	case "YEAR":
		return p.expect("MONTH")
	case "DAY":
		if p.match("HOUR", "MINUTE") {
			return nil
		}
	case "HOUR":
		if p.match("MINUTE") {
			return nil
		}
	case "MINUTE":
	default:
		return p.err("invalid interval range")
	}
	if err := p.expect("SECOND"); err != nil {
		return err
	}
	return p.precision(false)
}

func (p *parser) precision(scale bool) error {
	if !p.match("(") {
		return nil
	}
	for {
		if p.cur().kind != 'n' || strings.ContainsAny(p.cur().text, ".eE") {
			return p.err("expected integer precision")
		}
		p.i++
		if !scale || !p.match(",") {
			break
		}
		scale = false
	}
	return p.expect(")")
}
