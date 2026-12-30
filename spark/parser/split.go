package parser

// Segment includes its terminating semicolon, if present.
type Segment struct {
	Text      string
	ByteStart int
	ByteEnd   int
}

// Empty reports whether the segment holds no Spark SQL statement (only
// whitespace, comments, and semicolons). Malformed spans such as unclosed
// block comments, strings, or backtick identifiers are non-empty so callers
// such as Parse or ValidateQuery can report the lexical error.
func (s Segment) Empty() bool {
	l := NewLexer(s.Text)
	for {
		tok := l.NextToken()
		if l.Err() != nil {
			return false
		}
		switch tok.Kind {
		case tokEOF:
			return true
		case tokSemicolon:
			continue
		default:
			return false
		}
	}
}

// Split follows Spark 3.5.3 singleStatement. Delimiters in quoted
// identifiers, comments and string literals are part of the token.
func Split(script string) []Segment {
	var segments []Segment
	l := NewLexer(script)
	start := 0
	for {
		tok := l.NextToken()
		if tok.Kind == tokEOF || l.Err() != nil {
			break
		}
		if tok.Kind == tokSemicolon {
			segments = append(segments, Segment{script[start:tok.End], start, tok.End})
			start = tok.End
		}
	}
	if start < len(script) {
		segments = append(segments, Segment{script[start:], start, len(script)})
	}
	return segments
}
