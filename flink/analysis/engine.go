// Package analysis exposes Flink SQL through Omni's analysis contracts.
package analysis

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/bytebase/omni/analysis"
	"github.com/bytebase/omni/flink/parser"
)

// Engine is stateless. Each script owns its session.
var Engine engine

type engine struct{}

var (
	_ analysis.Splitter               = Engine
	_ analysis.Parser                 = Engine
	_ analysis.StatementClassifier    = Engine
	_ analysis.TableReferenceResolver = Engine
	_ analysis.Diagnoser              = Engine
	_ analysis.StatementRanger        = Engine
)

func (engine) Split(script string) ([]analysis.Statement, error) {
	var out []analysis.Statement
	for _, seg := range parser.Split(script) {
		out = append(out, analysis.Statement{Text: seg.Text, Empty: seg.Empty(), Start: seg.ByteStart, End: seg.ByteEnd})
	}
	return out, nil
}

// Parse retains segment-relative node offsets. Errors point into the script.
func (e engine) Parse(script string) ([]analysis.ParsedStatement, error) {
	segments, err := e.Split(script)
	if err != nil {
		return nil, err
	}
	var out []analysis.ParsedStatement
	for _, seg := range segments {
		if seg.Empty {
			continue
		}
		n, err := parseOne(seg.Text)
		if err != nil {
			var pe *parser.ParseError
			if !errors.As(err, &pe) {
				return nil, err
			}
			return nil, &analysis.SyntaxError{Position: analysis.PositionAt(script, seg.Start+pe.Position), Message: pe.Error(), RawMessage: pe.Message}
		}
		out = append(out, analysis.ParsedStatement{Statement: seg, Node: n})
	}
	return out, nil
}

func parseOne(text string) (*parser.Statement, error) {
	r, err := parser.Parse(text)
	if err != nil {
		return nil, err
	}
	if len(r.Statements) != 1 {
		return nil, fmt.Errorf("expected exactly one statement")
	}
	return &r.Statements[0], nil
}

// Diagnose continues at the next lexical statement after a syntax error.
func (engine) Diagnose(script string) []analysis.Diagnostic {
	var out []analysis.Diagnostic
	var positions *analysis.Positions
	for _, seg := range parser.Split(script) {
		if seg.Empty() {
			continue
		}
		if _, err := parseOne(seg.Text); err != nil {
			if positions == nil {
				positions = analysis.NewPositions(script)
			}
			offset, msg := seg.ByteStart, err.Error()
			var pe *parser.ParseError
			if errors.As(err, &pe) {
				offset += pe.Position
				msg = pe.Message
			}
			out = append(out, analysis.Diagnostic{Start: positions.At(offset), Message: msg})
		}
	}
	return out
}

func (engine) StatementRanges(script string) []analysis.LSPRange {
	var ranges []analysis.ByteRange
	for _, seg := range parser.Split(script) {
		if !seg.Empty() {
			text := strings.TrimLeftFunc(seg.Text, unicode.IsSpace)
			ranges = append(ranges, analysis.ByteRange{Start: seg.ByteEnd - len(text), End: seg.ByteEnd})
		}
	}
	return analysis.LSPRanges(script, ranges)
}

func (engine) StatementTypes(stmt analysis.ParsedStatement) []analysis.StatementType {
	n, ok := stmt.Node.(*parser.Statement)
	if !ok || n == nil {
		return []analysis.StatementType{analysis.StatementTypeUnspecified}
	}
	if kind, ok := types[n.Kind]; ok {
		return []analysis.StatementType{kind}
	}
	switch n.Kind {
	case "QUERY", "SHOW", "DESCRIBE", "EXPLAIN", "USE", "SET", "RESET", "USE_CATALOG", "DESC":
		return nil
	}
	return []analysis.StatementType{analysis.StatementTypeUnspecified}
}

var types = map[string]analysis.StatementType{
	"INSERT":          analysis.Insert,
	"UPDATE":          analysis.Update,
	"DELETE":          analysis.Delete,
	"MERGE":           analysis.Merge,
	"CREATE_TABLE":    analysis.CreateTable,
	"REPLACE_TABLE":   analysis.CreateTable,
	"CREATE_VIEW":     analysis.CreateView,
	"DROP_TABLE":      analysis.DropTable,
	"DROP_VIEW":       analysis.DropView,
	"ALTER_TABLE":     analysis.AlterTable,
	"ALTER_VIEW":      analysis.AlterView,
	"CREATE_FUNCTION": analysis.CreateFunction,
	"DROP_FUNCTION":   analysis.DropFunction,
	"TRUNCATE":        analysis.Truncate,
	"STATEMENT_SET":   analysis.Insert,
	"CREATE_DATABASE": analysis.CreateDatabase,
	"DROP_DATABASE":   analysis.DropDatabase,
	"ALTER_DATABASE":  analysis.AlterDatabase,
}
