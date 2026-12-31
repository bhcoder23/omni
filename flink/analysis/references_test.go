package analysis

import (
	"context"
	"slices"
	"testing"

	common "github.com/bytebase/omni/analysis"
)

func TestTableReferencesSession(t *testing.T) {
	const sql = "USE CATALOG lake; USE mall; CREATE TEMPORARY VIEW mock_v AS SELECT 1; INSERT OVERWRITE dst SELECT * FROM mock_v; MERGE INTO dst d USING src s ON d.id=s.id WHEN MATCHED THEN UPDATE SET v=s.v WHEN NOT MATCHED THEN INSERT VALUES(s.id)"
	parsed, err := Engine.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(context.Background(), common.QuerySpanRequest{}, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 5 || len(refs[2]) != 1 || !refs[2][0].Temporary || len(refs[3]) != 2 || !refs[3][0].Overwrite || refs[3][1].Resource.Table != "mock_v" {
		t.Fatal(refs)
	}
	if !slices.Equal(refs[4][0].Actions, []common.StatementType{common.Update, common.Insert}) {
		t.Fatal(refs)
	}
}

func TestScriptPositions(t *testing.T) {
	const sql = "; -- 注释;\r\n SELECT 'a;b'; EXECUTE STATEMENT SET BEGIN INSERT INTO a SELECT * FROM src; INSERT INTO b SELECT * FROM dim; END; SELECT * FROM last_t;"
	statements, err := Engine.Parse(sql)
	if err != nil || len(statements) != 3 {
		t.Fatal(statements, err)
	}
	refs, err := Engine.TableReferences(t.Context(), common.QuerySpanRequest{}, statements)
	if err != nil || len(refs[1]) != 4 || len(refs[2]) != 1 {
		t.Fatal(refs, err)
	}
	for _, rows := range refs {
		for _, r := range rows {
			if sql[r.Range.Start:r.Range.End] != r.Resource.Table {
				t.Fatal(r)
			}
		}
	}
	const broken = "SELECT '中文';\r\nSELECT * FROM ;\n SELECT 1;\nSELECT 'unclosed"
	ds := Engine.Diagnose(broken)
	if len(ds) != 2 || ds[0].Start != (common.Position{Line: 2, Column: 15}) || ds[1].Start != (common.Position{Line: 4, Column: 8}) {
		t.Fatal(ds)
	}
	if got, err := Engine.Parse(broken); got != nil || err == nil {
		t.Fatal(got, err)
	}
}

func TestTemporaryDefaultNamespace(t *testing.T) {
	const sql = "CREATE TEMPORARY VIEW v AS SELECT * FROM src; SELECT * FROM default_catalog.default_database.v; SELECT * FROM other.default_database.v; DROP TEMPORARY VIEW default_catalog.default_database.v; SELECT * FROM v"
	parsed, err := Engine.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(t.Context(), common.QuerySpanRequest{}, parsed)
	if err != nil || len(refs) != 5 || refs[0][1].Resource != (common.ColumnResource{Table: "src"}) || !refs[1][0].Temporary || refs[2][0].Temporary || refs[4][0].Temporary {
		t.Fatal(refs, err)
	}
}
