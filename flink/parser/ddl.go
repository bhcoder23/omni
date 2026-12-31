package parser

// SqlCreateTable, Watermark and metadata columns in parserImpls.ftl.
func (p *parser) create(s *Statement) (string, error) {
	if p.match("OR") {
		if err := p.expect("REPLACE"); err != nil {
			return "", err
		}
	}
	temporary := p.match("TEMPORARY")
	s.Temporary = temporary
	if temporary && p.match("SYSTEM") {
		if err := p.expect("FUNCTION"); err != nil {
			return "", err
		}
		return "CREATE_SYSTEM_FUNCTION", p.createObject(s, "SYSTEM_FUNCTION")
	}
	if p.match("FUNCTION") {
		return "CREATE_FUNCTION", p.createObject(s, "FUNCTION")
	}
	if !temporary && p.match("DATABASE", "CATALOG") {
		kind := p.toks[p.i-1].key()
		return "CREATE_" + kind, p.createObject(s, kind)
	}
	view := p.match("VIEW")
	if !view && !p.match("TABLE") {
		return "", p.err("expected TABLE or VIEW")
	}
	if p.next().key() == "NOT" && p.match("IF") {
		if err := p.words("NOT", "EXISTS"); err != nil {
			return "", err
		}
	}
	if !view {
		return "CREATE_TABLE", p.createTable(false)
	}
	if err := p.name(true); err != nil {
		return "", err
	}
	if p.cur().text == "(" {
		if err := p.columns(); err != nil {
			return "", err
		}
	}
	if p.match("COMMENT") {
		if err := p.literal(); err != nil {
			return "", err
		}
	}
	if err := p.expect("AS"); err != nil {
		return "", err
	}
	return "CREATE_VIEW", p.query()
}

func (p *parser) createTable(replace bool) error {
	if err := p.name(true); err != nil {
		return err
	}
	if p.match("(") {
		watermark := false
		for {
			if p.match("WATERMARK") {
				if watermark {
					return p.err("duplicate watermark")
				}
				watermark = true
				if err := p.expect("FOR"); err != nil {
					return err
				}
				if _, err := p.ident(); err != nil {
					return err
				}
				if err := p.expect("AS"); err != nil {
					return err
				}
				if err := p.expr(); err != nil {
					return err
				}
			} else if p.cur().key() == "PRIMARY" || p.cur().key() == "CONSTRAINT" || p.cur().key() == "UNIQUE" {
				if err := p.constraint(true); err != nil {
					return err
				}
			} else {
				if err := p.column(); err != nil {
					return err
				}
				if p.match("COMMENT") {
					if err := p.literal(); err != nil {
						return err
					}
				}
			}
			if !p.match(",") {
				break
			}
		}
		if err := p.expect(")"); err != nil {
			return err
		}
	}
	if p.match("COMMENT") {
		if err := p.literal(); err != nil {
			return err
		}
	}
	if p.match("PARTITIONED") {
		if err := p.expect("BY"); err != nil {
			return err
		}
		if err := p.columns(); err != nil {
			return err
		}
	}
	if p.match("WITH") {
		if err := p.properties(true); err != nil {
			return err
		}
	}
	if p.match("AS") {
		return p.query()
	}
	if replace {
		return p.err("expected AS query")
	}
	if p.match("LIKE") {
		if err := p.name(false); err != nil {
			return err
		}
		if p.match("(") {
			for p.match("INCLUDING", "EXCLUDING", "OVERWRITING") {
				if !p.match("OPTIONS", "ALL", "WATERMARKS", "CONSTRAINTS", "GENERATED", "METADATA", "PARTITIONS", "DISTRIBUTION") {
					return p.err("expected LIKE option")
				}
			}
			if err := p.expect(")"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *parser) column() error {
	if _, err := p.ident(); err != nil {
		return err
	}
	if p.match("AS") {
		return p.expr()
	}
	if p.cur().key() == "INTERVAL" {
		return p.err("interval column types are unsupported")
	}
	if err := p.extendedType(); err != nil {
		return err
	}
	if p.match("METADATA") {
		if p.match("FROM") {
			if p.cur().kind != 's' {
				return p.err("expected metadata key")
			}
			p.i++
		}
		p.match("VIRTUAL")
	}
	if p.cur().key() == "PRIMARY" || p.cur().key() == "UNIQUE" || p.cur().key() == "CONSTRAINT" {
		return p.constraint(false)
	}
	return nil
}

func (p *parser) enforced() error {
	if p.match("NOT") {
		return p.expect("ENFORCED")
	}
	p.match("ENFORCED")
	return nil
}

// ExtendedDataType wraps a TypeName with optional nullability, including
// the key and value of a MAP and each field in a ROW.
func (p *parser) extendedType() error {
	if err := p.dataType(); err != nil {
		return err
	}
	if p.match("NOT") {
		return p.expect("NULL")
	}
	p.match("NULL")
	return nil
}

func (p *parser) dataType() error {
	if err := p.enterNesting(); err != nil {
		return err
	}
	defer p.leaveNesting()
	switch {
	case p.match("INTERVAL"):
		return p.intervalQualifier()
	case p.match("ARRAY", "MULTISET", "MAP"):
		pair := p.toks[p.i-1].key() == "MAP"
		if err := p.expect("<"); err != nil {
			return err
		}
		if err := p.extendedType(); err != nil {
			return err
		}
		if pair {
			if err := p.expect(","); err != nil {
				return err
			}
			if err := p.extendedType(); err != nil {
				return err
			}
		}
		return p.expect(">")
	case p.match("ROW"):
		end := ">"
		if p.match("(") {
			end = ")"
		} else if err := p.expect("<"); err != nil {
			return err
		}
		if p.match(end) {
			return nil
		}
		for {
			if _, err := p.ident(); err != nil {
				return err
			}
			if err := p.extendedType(); err != nil {
				return err
			}
			if p.cur().kind == 's' {
				p.i++
			}
			if !p.match(",") {
				break
			}
		}
		return p.expect(end)
	case p.match("DOUBLE"):
		p.match("PRECISION")
		return nil
	case p.match("TIMESTAMP"):
		if err := p.precision(false); err != nil {
			return err
		}
		if p.match("WITH") {
			return p.words("LOCAL", "TIME", "ZONE")
		}
		if p.match("WITHOUT") {
			return p.words("TIME", "ZONE")
		}
		return nil
	case p.match("REAL", "STRING", "BIGINT", "INT", "INTEGER", "SMALLINT", "TINYINT", "FLOAT", "BOOLEAN", "DATE", "BYTES"):
		return nil
	case p.match("VARCHAR", "CHAR", "DECIMAL", "TIME", "TIMESTAMP_LTZ", "BINARY", "VARBINARY"):
	default:
		_, err := p.path()
		return err
	}
	return p.precision(p.toks[p.i-1].key() == "DECIMAL")
}

func (p *parser) properties(options bool) error {
	if err := p.expect("("); err != nil {
		return err
	}
	for {
		if options {
			if p.cur().kind != 's' {
				return p.err("expected option key")
			}
			p.i++
		} else if _, err := p.ident(); err != nil {
			return err
		}
		if err := p.expect("="); err != nil {
			return err
		}
		if p.cur().kind != 's' && (options || p.cur().kind != 'n') {
			return p.err("expected literal value")
		}
		p.i++
		if !p.match(",") {
			break
		}
	}
	return p.expect(")")
}

func (p *parser) constraint(table bool) error {
	if p.match("CONSTRAINT") {
		if _, err := p.ident(); err != nil {
			return err
		}
	}
	if !p.match("UNIQUE") {
		if err := p.expect("PRIMARY"); err != nil {
			return err
		}
		if err := p.expect("KEY"); err != nil {
			return err
		}
	}
	if table {
		if err := p.columns(); err != nil {
			return err
		}
	}
	return p.enforced()
}

// SqlCreateCatalog, SqlCreateDatabase and SqlCreateFunction use different
// name arities and do not write table data.
func (p *parser) createObject(s *Statement, kind string) error {
	if p.next().key() == "NOT" && p.match("IF") {
		if err := p.words("NOT", "EXISTS"); err != nil {
			return err
		}
	}
	parts, err := p.path()
	if err != nil {
		return err
	}
	if (kind == "CATALOG" || kind == "SYSTEM_FUNCTION") && len(parts) != 1 {
		return p.err("expected a simple object name")
	}
	s.Object = parts
	if kind == "CATALOG" || kind == "DATABASE" {
		if p.match("COMMENT") {
			if err := p.literal(); err != nil {
				return err
			}
		}
		if p.match("WITH") {
			return p.properties(true)
		}
		return nil
	}
	if err := p.expect("AS"); err != nil {
		return err
	}
	if err := p.literal(); err != nil {
		return err
	}
	if p.match("LANGUAGE") {
		if p.match("SQL", "PYTHON") {
			return nil
		}
		if !p.match("JAVA", "SCALA") {
			return p.err("expected function language")
		}
	}
	if p.match("USING") {
		for {
			if err := p.expect("JAR"); err != nil {
				return err
			}
			if err := p.literal(); err != nil {
				return err
			}
			if !p.match(",") {
				break
			}
		}
	}
	return nil
}

func (p *parser) alter(s *Statement) error {
	if !p.match("TABLE", "VIEW", "DATABASE") {
		return p.err("expected TABLE, VIEW or DATABASE")
	}
	kind := p.toks[p.i-1].key()
	s.Kind = "ALTER_" + kind
	if kind == "TABLE" && p.next().key() == "EXISTS" && p.match("IF") {
		if err := p.expect("EXISTS"); err != nil {
			return err
		}
	}
	start := p.cur().Start
	obj, err := p.path()
	if err != nil {
		return err
	}
	s.Object = obj
	if kind == "TABLE" {
		p.names = append(p.names, NameRef{Loc: Loc{start, p.end()}, Parts: obj, Write: true})
	}
	switch {
	case kind == "VIEW" && p.match("AS"):
		return p.query()
	case kind != "DATABASE" && p.match("RENAME"):
		if !p.match("TO") {
			if kind != "TABLE" {
				return p.err("expected TO")
			}
			if _, err := p.path(); err != nil {
				return err
			}
			if err := p.expect("TO"); err != nil {
				return err
			}
		}
		_, err := p.path()
		return err
	case kind != "VIEW" && p.match("SET"):
		return p.properties(true)
	case kind == "TABLE" && p.match("COMPACT"):
		return nil
	case kind == "TABLE" && p.match("ADD", "MODIFY", "DROP"):
		action := p.toks[p.i-1].key()
		drop := action == "DROP"
		if action != "MODIFY" && (p.cur().key() == "PARTITION" || p.cur().key() == "IF" && (p.next().key() == "NOT" || p.next().key() == "EXISTS")) {
			return p.alterPartitions(drop)
		}
		if drop && p.match("PRIMARY") {
			return p.expect("KEY")
		}
		if drop && p.match("CONSTRAINT") {
			_, err := p.ident()
			return err
		}
		many := p.match("(")
		for {
			switch {
			case drop:
				if _, err := p.path(); err != nil {
					return err
				}
			case p.cur().key() == "PRIMARY" || p.cur().key() == "UNIQUE" || p.cur().key() == "CONSTRAINT":
				if err := p.constraint(true); err != nil {
					return err
				}
			default:
				if err := p.column(); err != nil {
					return err
				}
			}
			if !many {
				return nil
			}
			if !p.match(",") {
				return p.expect(")")
			}
		}
	}
	return p.err("unsupported ALTER action")
}
