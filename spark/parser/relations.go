package parser

import (
	"slices"
)

// atQualifyClause reports whether the word at offset starts a QUALIFY clause
// (sql-ref-syntax-qry-select-qualify). QUALIFY is no reserved word, so before
// the end of a relation or another clause it is a name.
func (p *Parser) atQualifyClause(offset int) bool {
	if tok := p.peek(offset); tok.Kind != tokIdent || !isWord(tok, "QUALIFY") {
		return false
	}
	switch p.peek(offset + 1).Kind {
	case tokLParen, tokDot, tokLBracket, tokRBracket, kwJOIN, kwON, kwUSING, kwAS:
		return false
	case kwINNER, kwCROSS, kwLEFT, kwRIGHT, kwFULL, kwSEMI, kwANTI, kwNATURAL:
		return p.peek(offset+2).Kind == tokLParen // the function of that name
	}
	return !p.isClauseStartAt(offset + 1)
}

// atRelationClause reports whether a clause of this file starts here, where a
// name would be the relation's alias.
func (p *Parser) atRelationClause() bool {
	return p.atMatchRecognize() || p.atWords("BIN", "BY") || p.atNearest() || p.atWatermark()
}

// parseRelationAlias parses the alias of a relation, before which a WATERMARK
// clause may come.
func (p *Parser) parseRelationAlias() error {
	return p.parseTableAlias()
}

// atWatermark reports whether WATERMARK starts the clause, which has DELAY OF
// before the relation ends, rather than names the relation.
func (p *Parser) atWatermark() bool {
	if !p.atWords("WATERMARK") {
		return false
	}
	for off := 1; ; off++ {
		tok := p.peek(off)
		switch tok.Kind {
		case tokEOF, tokSemicolon, tokRParen, tokComma, kwJOIN, kwWHERE, kwSELECT:
			return false
		case tokLParen, tokLBracket:
			if off = p.matchingCloseOffset(off); off < 0 {
				return false
			}
		default:
			if off > 1 && isWord(tok, "DELAY") && isWord(p.peek(off+1), "OF") {
				return true
			}
		}
	}
}

// Bind the alias to this occurrence before returning to the surrounding
// query. A CTE reference is not a new physical table.
func (p *Parser) tableReference(parts []string, loc Loc) error {
	index := len(p.names)
	p.recordTableRef(parts, loc)
	recorded := len(p.names) > index
	if p.isTemporalClauseStart() {
		if err := p.parseTemporalClause(); err != nil {
			return err
		}
	}
	if p.cur().Kind == kwTABLESAMPLE && p.peek(1).Kind == tokLParen {
		if err := p.parseSample(); err != nil {
			return err
		}
	}
	start := p.pos
	if err := p.parseRelationAlias(); err != nil {
		return err
	}
	if recorded && p.pos > start {
		if p.toks[start].Kind == kwAS && start+1 < p.pos {
			start++
		}
		if p.toks[start].Kind != tokLParen {
			p.names[index].Alias = unquoteIdentPart(p.toks[start].Text)
		}
	}
	return nil
}

var nearestWords = []string{"APPROX", "EXACT"}

// atNearest reports whether a NEAREST BY clause starts here.
func (p *Parser) atNearest() bool {
	return slices.ContainsFunc(nearestWords, func(w string) bool { return p.atWords(w, "NEAREST") }) &&
		(p.peek(2).Kind == kwBY || p.peek(2).Kind == tokInt)
}

// matchRecognizeWords are the words a MATCH_RECOGNIZE body can start with.
var matchRecognizeWords = []string{"PARTITION", "ORDER", "MEASURES", "ONE", "ALL", "AFTER", "PATTERN"}

// atMatchRecognize reports whether a MATCH_RECOGNIZE clause starts here,
// rather than an alias of that name with a list of columns.
func (p *Parser) atMatchRecognize() bool {
	if !p.atWords("MATCH_RECOGNIZE", "(") || p.peek(3).Kind == tokComma || p.peek(3).Kind == tokRParen {
		return false
	}
	return slices.ContainsFunc(matchRecognizeWords, func(w string) bool { return isWord(p.peek(2), w) })
}
