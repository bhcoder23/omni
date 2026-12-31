package parser

// Spark 3.5.3 SqlBaseParser.g4: createOrReplaceTableColTypeList.
// Column options can appear in any order, once per column.
func (p *Parser) createColumns() error {
	if _, err := p.expect(tokLParen); err != nil {
		return err
	}
	for {
		if _, err := p.parseErrorCapturingIdentifier(); err != nil {
			return err
		}
		if err := p.parseDataType(); err != nil {
			return err
		}
		var notNull, comment, generated, def bool
	options:
		for {
			switch {
			case !notNull && p.isNot():
				notNull = true
				p.advance()
				if _, err := p.expect(kwNULL); err != nil {
					return err
				}
			case !comment && p.cur().Kind == kwCOMMENT:
				comment = true
				if err := p.parseCommentSpec(); err != nil {
					return err
				}
			case !def && p.cur().Kind == kwDEFAULT:
				def = true
				if err := p.parseDefaultExpression(); err != nil {
					return err
				}
			case !generated && p.match(kwGENERATED):
				generated = true
				if err := p.expectWords("ALWAYS", "AS", "("); err != nil {
					return err
				}
				if err := p.parseStoredExpression(); err != nil {
					return err
				}
				if _, err := p.expect(tokRParen); err != nil {
					return err
				}
			default:
				break options
			}
		}
		if !p.match(tokComma) {
			break
		}
	}
	_, err := p.expect(tokRParen)
	return err
}
