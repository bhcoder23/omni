package analysis

import (
	"context"
	common "github.com/bytebase/omni/analysis"
	"slices"
	"testing"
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
