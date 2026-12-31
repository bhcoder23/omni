package analysis

import (
	"context"
	"slices"
	"testing"

	common "github.com/bytebase/omni/analysis"
)

func TestTableReferencesSession(t *testing.T) {
	const sql = "CREATE TEMP VIEW v AS SELECT * FROM src; INSERT OVERWRITE dst SELECT * FROM v; MERGE INTO dst d USING src s ON d.id=s.id WHEN MATCHED THEN UPDATE SET v=s.v WHEN NOT MATCHED THEN INSERT (id) VALUES(s.id); DROP VIEW v"
	got, err := Engine.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(context.Background(), common.QuerySpanRequest{}, got)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 4 {
		t.Fatal(refs)
	}
	if len(refs[0]) != 2 || !refs[0][0].Temporary || len(refs[1]) != 2 || !refs[1][0].Overwrite || refs[1][1].Resource.Table != "v" {
		t.Fatal(refs)
	}
	if len(refs[2]) != 2 || !slices.Equal(refs[2][0].Actions, []common.StatementType{common.Update, common.Insert}) {
		t.Fatal(refs)
	}
	if len(refs[3]) != 1 || !refs[3][0].Temporary {
		t.Fatal(refs)
	}
}

func TestTableReferencesNoExecution(t *testing.T) {
	parsed, err := Engine.Parse("EXPLAIN INSERT OVERWRITE dst SELECT * FROM src")
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(context.Background(), common.QuerySpanRequest{}, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0] != nil {
		t.Fatal(refs)
	}
}

func TestTableReferenceRange(t *testing.T) {
	sql := "SELECT * FROM lake.mall.orders"
	parsed, err := Engine.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(context.Background(), common.QuerySpanRequest{}, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if got := sql[refs[0][0].Range.Start:refs[0][0].Range.End]; got != "lake.mall.orders" {
		t.Fatal(got)
	}
}

func TestQualifiedMetadataAndMerge(t *testing.T) {
	const sql = "USE lake.sales; SHOW COLUMNS FROM orders IN archive; SHOW TBLPROPERTIES orders; ALTER TABLE orders ADD COLUMNS (note STRING); MERGE INTO dst t USING src s ON t.id=s.id WHEN MATCHED AND s.deleted THEN DELETE WHEN MATCHED THEN UPDATE SET v=s.v WHEN NOT MATCHED THEN INSERT (id,v) VALUES(s.id,s.v)"
	parsed, err := Engine.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(t.Context(), common.QuerySpanRequest{}, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if refs[1][0].Resource.String() != "lake.archive.orders" || refs[2][0].Resource.String() != "lake.sales.orders" || !slices.Equal(refs[3][0].Actions, []common.StatementType{common.AlterTable}) {
		t.Fatal(refs)
	}
	if !slices.Equal(refs[4][0].Actions, []common.StatementType{common.Delete, common.Update, common.Insert}) {
		t.Fatal(refs[4])
	}
}

func TestLiteralIdentifier(t *testing.T) {
	const sql = "WITH src AS (SELECT * FROM IDENTIFIER('lake.db.`a.b`')) INSERT INTO IDENTIFIER('lake.db.dst') SELECT * FROM IDENTIFIER('src')"
	stmts, err := Engine.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(t.Context(), common.QuerySpanRequest{}, stmts)
	if err != nil || len(refs[0]) != 2 || refs[0][0].Resource.Table != "a.b" || refs[0][1].Resource.Table != "dst" || !slices.Equal(refs[0][1].Actions, []common.StatementType{common.Insert}) {
		t.Fatal(refs, err)
	}
	for _, q := range []string{"SELECT * FROM IDENTIFIER(:name)", "SELECT * FROM IDENTIFIER('a' || 'b')", "SELECT * FROM IDENTIFIER('x; SELECT 1')"} {
		stmts, err := Engine.Parse(q)
		if err != nil {
			t.Fatal(err)
		}
		if result, err := Engine.TableReferences(t.Context(), common.QuerySpanRequest{}, stmts); err == nil || result != nil {
			t.Fatal(q, result, err)
		}
	}
}
