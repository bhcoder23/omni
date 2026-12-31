package analysis

import (
	"context"
	"fmt"
	"strings"

	"github.com/bytebase/omni/analysis"
	"github.com/bytebase/omni/spark/parser"
)

// Spark resolves local temporary views before single-part catalog names.
// Global temporary views require the global_temp qualifier. Resolve the
// defining query before making a declaration visible to later statements.
func (engine) TableReferences(ctx context.Context, req analysis.QuerySpanRequest, stmts []analysis.ParsedStatement) ([][]analysis.TableReference, error) {
	catalog, schema := req.DefaultDatabase, req.DefaultSchema
	temporary := map[analysis.ColumnResource]bool{}
	out := make([][]analysis.TableReference, len(stmts))
	for i, stmt := range stmts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, ok := stmt.Node.(*parser.ParsedStmt)
		if !ok || n == nil {
			return nil, fmt.Errorf("statement %d: expected Spark node", i+1)
		}
		names := n.Names
		switch n.Kind {
		case parser.StmtUse:
			switch len(n.Object) {
			case 1:
				schema = n.Object[0]
			case 2:
				catalog, schema = n.Object[0], n.Object[1]
			default:
				return nil, fmt.Errorf("statement %d: unsupported namespace", i+1)
			}
			continue
		case parser.StmtSetCatalog:
			if len(n.Object) != 1 {
				return nil, fmt.Errorf("statement %d: invalid catalog", i+1)
			}
			if catalog != n.Object[0] {
				catalog, schema = n.Object[0], ""
			}
			continue
		case parser.StmtDropView, parser.StmtDropTable:
			if len(n.Object) == 0 {
				return nil, fmt.Errorf("statement %d: dynamic DROP target", i+1)
			}
			names = []parser.NameRef{{TableRef: parser.TableRef{Parts: n.Object, Loc: n.TargetLoc}, Write: true}}
		case parser.StmtExplain, parser.StmtCreateNamespace, parser.StmtSet, parser.StmtReset:
			continue
		case parser.StmtShow, parser.StmtAlterTable, parser.StmtDescribe, parser.StmtQuery, parser.StmtInsert, parser.StmtMultiInsert, parser.StmtUpdate, parser.StmtDelete, parser.StmtMerge, parser.StmtCreateView, parser.StmtCreateTable, parser.StmtCreateTableLike, parser.StmtReplaceTable, parser.StmtTruncate, parser.StmtLoadData:
		default:
			return nil, fmt.Errorf("statement %d: unsupported Spark table references for %s", i+1, n.Kind)
		}
		var declaration analysis.ColumnResource
		for _, name := range names {
			if name.Kind != parser.NameTable {
				continue
			}
			if name.Dynamic || len(name.Parts) == 0 || len(name.Parts) > 3 {
				return nil, fmt.Errorf("statement %d: unresolved table at byte %d", i+1, stmt.Start+name.Loc.Start)
			}
			key := tempKey(name.Parts)
			local := temporary[key]
			if name.Write && (n.Kind == parser.StmtCreateView || n.Kind == parser.StmtCreateTable || n.Kind == parser.StmtCreateTableLike || n.Kind == parser.StmtReplaceTable) {
				local = n.Temporary
				if local {
					if len(name.Parts) != 1 {
						return nil, fmt.Errorf("statement %d: qualified temporary declaration", i+1)
					}
					if n.Global {
						key.Schema = "global_temp"
					}
					declaration = key
				}
			}
			r := analysis.TableReference{
				MetadataOnly: n.Kind == parser.StmtShow || n.Kind == parser.StmtDescribe,
				Range:        analysis.ByteRange{Start: stmt.Start + name.Loc.Start, End: stmt.Start + name.Loc.End}, Temporary: local,
				Alias: name.Alias, Overwrite: name.Overwrite,
			}
			if local {
				r.Resource = key
			} else {
				r.Resource = analysis.ColumnResource{Database: catalog, Schema: schema, Table: name.Parts[len(name.Parts)-1]}
				if len(name.Parts) >= 2 {
					r.Resource.Schema = name.Parts[len(name.Parts)-2]
				}
				if len(name.Parts) == 3 {
					r.Resource.Database = name.Parts[0]
				}
			}
			if name.Write {
				if n.Kind == parser.StmtMerge {
					for _, action := range n.MergeActions {
						r.Actions = append(r.Actions, types[action])
					}
				} else {
					r.Actions = []analysis.StatementType{types[n.Kind]}
				}
			}
			out[i] = append(out[i], r)
		}
		if n.Kind == parser.StmtDropView || n.Kind == parser.StmtDropTable {
			delete(temporary, tempKey(n.Object))
		}
		if declaration.Table != "" {
			temporary[declaration] = true
		}
	}
	return out, nil
}

func tempKey(parts []string) analysis.ColumnResource {
	if len(parts) == 1 {
		return analysis.ColumnResource{Table: strings.ToLower(parts[0])}
	}
	if len(parts) == 2 && strings.EqualFold(parts[0], "global_temp") {
		return analysis.ColumnResource{Schema: "global_temp", Table: strings.ToLower(parts[1])}
	}
	return analysis.ColumnResource{}
}
