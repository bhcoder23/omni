package analysis

import (
	"context"
	"fmt"

	"github.com/bytebase/omni/analysis"
	"github.com/bytebase/omni/trino/ast"
	"github.com/bytebase/omni/trino/parser"
)

var _ analysis.TableReferenceResolver = Engine

// TableReferences preserves occurrences and missing qualifiers. Unlike Accesses
// it does not expand views or resolve connector functions through a catalog.
func (engine) TableReferences(ctx context.Context, req analysis.QuerySpanRequest, statements []analysis.ParsedStatement) ([][]analysis.TableReference, error) {
	out := make([][]analysis.TableReference, len(statements))
	for i, stmt := range statements {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		node := stmt.Node
		if explain, ok := node.(*parser.ExplainStmt); ok {
			if _, ok := explain.Statement.(*parser.QueryStmt); !ok {
				return nil, fmt.Errorf("statement %d: expected explained query", i+1)
			}
			node = explain.Statement
		}
		var target *ast.QualifiedName
		var action analysis.StatementType
		var metadata bool
		switch n := node.(type) {
		case *parser.UseStmt:
			if n.Catalog != nil {
				req.DefaultDatabase = n.Catalog.Normalize()
			}
			req.DefaultSchema = n.Schema.Normalize()
			continue
		case *parser.QueryStmt:
			if len(n.Session) > 0 {
				return nil, fmt.Errorf("statement %d: session properties", i+1)
			}
		case *parser.ShowStmt:
			if n.Kind == parser.ShowStatsForQuery {
				return nil, fmt.Errorf("statement %d: query stored as text", i+1)
			}
			metadata = true
		case *parser.InsertStmt:
			target, action = n.Target, analysis.Insert
		case *parser.CreateTableAsStmt:
			target, action = n.Name, analysis.CreateTable
		case *parser.CreateTableStmt:
			target, action = n.Name, analysis.CreateTable
		default:
			return nil, fmt.Errorf("statement %d: unsupported references for %T", i+1, node)
		}
		aliases := map[*ast.QualifiedName]string{}
		reader := nameReader{withQueries: map[string]int{}}
		reader.observe = func(v any) error {
			switch n := v.(type) {
			case *parser.AliasedRelation:
				if t, ok := n.Inner.(*parser.TableRelation); ok && n.Alias != nil {
					aliases[t.Name] = n.Alias.Normalize()
				}
			case *parser.TableFunctionCall:
				return fmt.Errorf("unresolved table function")
			case *parser.SubqueryExpr:
				if n.Query == nil {
					return fmt.Errorf("unresolved subquery")
				}
			case *parser.Query:
				if len(n.Functions) > 0 || n.With != nil && n.With.Recursive {
					return fmt.Errorf("unsupported query scope")
				}
			}
			return nil
		}
		reader.reference = func(name *ast.QualifiedName) error {
			if name == nil || len(name.Parts) == 0 || len(name.Parts) > 3 {
				return fmt.Errorf("invalid table name")
			}
			t, ok := tableAccessOf(name)
			if !ok || t.Table == "" || len(name.Parts) >= 2 && t.Schema == "" || len(name.Parts) == 3 && t.Catalog == "" {
				return fmt.Errorf("empty table name component")
			}
			if t.Catalog == "" {
				t.Catalog = req.DefaultDatabase
			}
			if t.Schema == "" {
				t.Schema = req.DefaultSchema
			}
			r := analysis.TableReference{Resource: analysis.ColumnResource{Database: t.Catalog, Schema: t.Schema, Table: t.Table}, Range: analysis.ByteRange{Start: stmt.Start + name.Start, End: stmt.Start + name.End}, Alias: aliases[name], MetadataOnly: metadata}
			if name == target {
				r.Actions = []analysis.StatementType{action}
			}
			out[i] = append(out[i], r)
			return nil
		}
		reader.read(node)
		if reader.err != nil {
			return nil, fmt.Errorf("statement %d: %w", i+1, reader.err)
		}
	}
	return out, nil
}

// StatementTypes classifies the operations supported by TableReferences.
func (engine) StatementTypes(stmt analysis.ParsedStatement) []analysis.StatementType {
	switch stmt.Node.(type) {
	case *parser.QueryStmt, *parser.UseStmt, *parser.ExplainStmt, *parser.ShowStmt:
		return nil
	case *parser.InsertStmt:
		return []analysis.StatementType{analysis.Insert}
	case *parser.CreateTableStmt, *parser.CreateTableAsStmt:
		return []analysis.StatementType{analysis.CreateTable}
	default:
		return []analysis.StatementType{analysis.StatementTypeUnspecified}
	}
}
