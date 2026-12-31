// Package analysis exposes Spark SQL through Omni's analysis contracts.
package analysis

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/bytebase/omni/analysis"
	"github.com/bytebase/omni/spark/parser"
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

func parseOne(text string) (*parser.ParsedStmt, error) {
	r, err := parser.Parse(text)
	if err != nil {
		return nil, err
	}
	if len(r.Statements) != 1 {
		return nil, fmt.Errorf("expected exactly one statement")
	}
	return r.Statements[0].(*parser.ParsedStmt), nil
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
	n, ok := stmt.Node.(*parser.ParsedStmt)
	if !ok || n == nil {
		return []analysis.StatementType{analysis.StatementTypeUnspecified}
	}
	if kind, ok := types[n.Kind]; ok {
		return []analysis.StatementType{kind}
	}
	switch n.Kind {
	case parser.StmtQuery, parser.StmtShow, parser.StmtDescribe, parser.StmtExplain, parser.StmtUse, parser.StmtSet, parser.StmtReset, parser.StmtSetCatalog:
		return nil
	}
	return []analysis.StatementType{analysis.StatementTypeUnspecified}
}

var types = map[parser.StmtKind]analysis.StatementType{
	parser.StmtInsert:          analysis.Insert,
	parser.StmtUpdate:          analysis.Update,
	parser.StmtDelete:          analysis.Delete,
	parser.StmtMerge:           analysis.Merge,
	parser.StmtCreateTable:     analysis.CreateTable,
	parser.StmtReplaceTable:    analysis.CreateTable,
	parser.StmtCreateView:      analysis.CreateView,
	parser.StmtDropTable:       analysis.DropTable,
	parser.StmtDropView:        analysis.DropView,
	parser.StmtAlterTable:      analysis.AlterTable,
	parser.StmtAlterView:       analysis.AlterView,
	parser.StmtCreateFunction:  analysis.CreateFunction,
	parser.StmtDropFunction:    analysis.DropFunction,
	parser.StmtTruncate:        analysis.Truncate,
	parser.StmtMultiInsert:     analysis.Insert,
	parser.StmtCreateTableLike: analysis.CreateTable,
	parser.StmtLoadData:        analysis.Insert,
	parser.StmtCreateNamespace: analysis.CreateSchema,
	parser.StmtDropNamespace:   analysis.DropSchema,
	parser.StmtCreateIndex:     analysis.CreateIndex,
	parser.StmtDropIndex:       analysis.DropIndex,
	parser.StmtComment:         analysis.Comment,
}
