package analysis

import (
	"context"
	"fmt"

	"github.com/bytebase/omni/analysis"
	"github.com/bytebase/omni/flink/parser"
)

// Flink CatalogManager keys temporary objects by the fully resolved
// ObjectIdentifier. Switching catalogs also switches the default database.
func (engine) TableReferences(ctx context.Context, req analysis.QuerySpanRequest, stmts []analysis.ParsedStatement) ([][]analysis.TableReference, error) {
	catalog, schema := req.DefaultDatabase, req.DefaultSchema
	temporary := map[analysis.ColumnResource]bool{}
	out := make([][]analysis.TableReference, len(stmts))
	for i, stmt := range stmts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, ok := stmt.Node.(*parser.Statement)
		if !ok || n == nil {
			return nil, fmt.Errorf("statement %d: expected Flink node", i+1)
		}
		switch n.Kind {
		case "USE_CATALOG":
			if len(n.Object) != 1 {
				return nil, fmt.Errorf("statement %d: invalid catalog", i+1)
			}
			if catalog != n.Object[0] {
				catalog, schema = n.Object[0], ""
			}
			continue
		case "USE":
			switch len(n.Object) {
			case 1:
				schema = n.Object[0]
			case 2:
				catalog, schema = n.Object[0], n.Object[1]
			default:
				return nil, fmt.Errorf("statement %d: unsupported namespace", i+1)
			}
			continue
		case "EXPLAIN", "CREATE_DATABASE", "SET", "RESET", "BEGIN", "END":
			continue
		case "SHOW", "ALTER_TABLE", "DROP_VIEW", "DROP_TABLE", "DESCRIBE", "DESC", "QUERY", "INSERT", "STATEMENT_SET", "UPDATE", "DELETE", "MERGE", "CREATE_VIEW", "CREATE_TABLE", "REPLACE_TABLE", "TRUNCATE":
		default:
			return nil, fmt.Errorf("statement %d: unsupported Flink table references for %s", i+1, n.Kind)
		}
		var declaration analysis.ColumnResource
		for _, name := range n.Names {
			key, err := resource(catalog, schema, name.Parts)
			if err != nil {
				return nil, fmt.Errorf("statement %d: %w", i+1, err)
			}
			r := analysis.TableReference{
				MetadataOnly: n.Kind == "SHOW" || n.Kind == "DESCRIBE" || n.Kind == "DESC",
				Resource:     key, Range: analysis.ByteRange{Start: stmt.Start + name.Start, End: stmt.Start + name.End}, Temporary: temporary[temporaryKey(key)],
				Alias: name.Alias, Overwrite: name.Overwrite,
			}
			if name.Write {
				if n.Kind == "DROP_TABLE" || n.Kind == "DROP_VIEW" {
					r.Temporary = n.Temporary
					if n.Temporary {
						delete(temporary, temporaryKey(key))
					}
				}
				if n.Kind == "CREATE_VIEW" || n.Kind == "CREATE_TABLE" || n.Kind == "REPLACE_TABLE" {
					r.Temporary = n.Temporary
					if n.Temporary {
						declaration = key
					}
				}
				if n.Kind == "MERGE" {
					for _, action := range n.MergeActions {
						r.Actions = append(r.Actions, types[action])
					}
				} else {
					r.Actions = []analysis.StatementType{types[n.Kind]}
				}
			}
			out[i] = append(out[i], r)
		}
		if declaration.Table != "" {
			temporary[temporaryKey(declaration)] = true
		}
	}
	return out, nil
}

func resource(catalog, schema string, parts []string) (analysis.ColumnResource, error) {
	switch len(parts) {
	case 1:
	case 2:
		schema = parts[0]
	case 3:
		catalog, schema = parts[0], parts[1]
	default:
		return analysis.ColumnResource{}, fmt.Errorf("expected up to three table name components")
	}
	return analysis.ColumnResource{Database: catalog, Schema: schema, Table: parts[len(parts)-1]}, nil
}

// Resolve the built-in session defaults only for local identity comparisons.
// A physical short name must retain its missing components for the caller.
func temporaryKey(key analysis.ColumnResource) analysis.ColumnResource {
	if key.Database == "" {
		key.Database = "default_catalog"
	}
	if key.Database == "default_catalog" && key.Schema == "" {
		key.Schema = "default_database"
	}
	return key
}
