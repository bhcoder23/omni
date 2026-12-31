package analysis

import (
	"github.com/bytebase/omni/analysis"
	"testing"
)

func TestTableReferences(t *testing.T) {
	const text = "USE cat.db; INSERT INTO t WITH t AS (SELECT * FROM t x) SELECT * FROM t JOIN cat.b.u u ON true; SHOW CREATE TABLE t"
	statements, err := Engine.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Engine.TableReferences(t.Context(), analysis.QuerySpanRequest{}, statements)
	if err != nil || len(refs) != 3 || len(refs[1]) != 3 || len(refs[1][0].Actions) != 1 || refs[1][0].Actions[0] != analysis.Insert || refs[1][1].Alias != "x" || refs[1][1].Resource.String() != "cat.db.t" || refs[1][2].Resource.String() != "cat.b.u" || !refs[2][0].MetadataOnly {
		t.Fatal(refs, err)
	}
	for i, want := range []string{"t", "t", "cat.b.u"} {
		r := refs[1][i].Range
		if text[r.Start:r.End] != want {
			t.Fatal(r)
		}
	}
	for _, sql := range []string{"SELECT * FROM a.b.c.d", "SELECT * FROM TABLE(f(1))", "EXPLAIN ANALYZE DELETE FROM t", "WITH RECURSIVE q(n) AS (SELECT 1) SELECT * FROM q"} {
		stmts, err := Engine.Parse(sql)
		if err != nil {
			t.Fatal(sql, err)
		}
		if got, err := Engine.TableReferences(t.Context(), analysis.QuerySpanRequest{}, stmts); err == nil || got != nil {
			t.Fatal(sql, got)
		}
	}
}
