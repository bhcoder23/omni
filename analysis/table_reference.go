package analysis

import "context"

// TableReference is one relation occurrence in a query or data change.
// Resource uses Database for the catalog and Schema for the SQL database.
// Missing defaults remain empty. Range is relative to the original script.
// A read has no Actions. A MERGE carries one action per WHEN, in order.
type TableReference struct {
	Resource     ColumnResource
	Range        ByteRange
	Alias        string
	Actions      []StatementType
	Overwrite    bool
	Temporary    bool
	MetadataOnly bool // SHOW or DESCRIBE inspects an object without consuming its rows
}

// TableReferenceResolver resolves the parsed script in session order, with
// one slice per statement. It does not expand views, infer data flow or
// evaluate grants. It returns an error for unsupported statements or names
// it cannot represent. EXPLAIN does not execute its enclosed writes.
type TableReferenceResolver interface {
	TableReferences(context.Context, QuerySpanRequest, []ParsedStatement) ([][]TableReference, error)
}
