// Package analysis exposes Flink SQL through Omni's analysis contracts.
package analysis

import (
	"errors"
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
func (engine) Parse(script string) ([]analysis.ParsedStatement, error) {
	var out []analysis.ParsedStatement
	var failure error
	parser.Statements(script, func(seg parser.Segment, node *parser.Statement, err error) bool {
		if err != nil {
			failure = err
			var pe *parser.ParseError
			if errors.As(err, &pe) {
				failure = &analysis.SyntaxError{Position: analysis.PositionAt(script, pe.Position), Message: pe.Error(), RawMessage: pe.Message}
			}
			return false
		}
		out = append(out, analysis.ParsedStatement{Statement: analysis.Statement{Start: seg.ByteStart, End: seg.ByteEnd, Text: seg.Text}, Node: node})
		return true
	})
	if failure != nil {
		return nil, failure
	}
	return out, nil
}

func (engine) Diagnose(script string) []analysis.Diagnostic {
	var out []analysis.Diagnostic
	var positions *analysis.Positions
	parser.Statements(script, func(seg parser.Segment, _ *parser.Statement, err error) bool {
		if err == nil {
			return true
		}
		if positions == nil {
			positions = analysis.NewPositions(script)
		}
		offset, msg := seg.ByteStart, err.Error()
		var pe *parser.ParseError
		if errors.As(err, &pe) {
			offset, msg = pe.Position, pe.Message
		}
		out = append(out, analysis.Diagnostic{Start: positions.At(offset), Message: msg})
		return true
	})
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
