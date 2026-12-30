package analysis

import (
	"context"
	"slices"
	"testing"

	common "github.com/bytebase/omni/analysis"
	"github.com/bytebase/omni/spark/parser"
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
	parsed, _ := Engine.Parse(sql)
	refs, err := Engine.TableReferences(context.Background(), common.QuerySpanRequest{}, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if got := sql[refs[0][0].Range.Start:refs[0][0].Range.End]; got != "lake.mall.orders" {
		t.Fatal(got)
	}
	_ = parser.StmtQuery
}
