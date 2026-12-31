package engines

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bytebase/omni/analysis"
	"github.com/bytebase/omni/engine"
)

type referenceEngine interface {
	analysis.Parser
	analysis.TableReferenceResolver
}

func TestSQLReferences(t *testing.T) {
	for _, kind := range []engine.Kind{engine.Spark, engine.Flink} {
		t.Run(kind.String(), func(t *testing.T) {
			e, ok := Capability[referenceEngine](kind)
			if !ok {
				t.Fatal("missing reference resolver")
			}
			resolve := func(sql string) [][]analysis.TableReference {
				t.Helper()
				stmts, err := e.Parse(sql)
				if err != nil {
					t.Fatal(err)
				}
				refs, err := e.TableReferences(t.Context(), analysis.QuerySpanRequest{}, stmts)
				if err != nil {
					t.Fatal(err)
				}
				if len(refs) != len(stmts) {
					t.Fatal(refs)
				}
				return refs
			}
			sql := "USE lake.mall; /* 中文 */ SHOW TABLES IN mall; SHOW CREATE TABLE orders; SHOW PARTITIONS lake.mall.orders; SHOW COLUMNS FROM mall.orders"
			refs := resolve(sql)
			if len(refs[0])+len(refs[1]) != 0 {
				t.Fatal(refs)
			}
			for i, text := range []string{"orders", "lake.mall.orders", "mall.orders"} {
				rows := refs[i+2]
				if len(rows) != 1 || !rows[0].MetadataOnly || rows[0].Resource.String() != "lake.mall.orders" || len(rows[0].Actions) != 0 {
					t.Fatal(rows)
				}
				span := rows[0].Range
				if got := sql[span.Start:span.End]; got != text {
					t.Errorf("span %q, want %q", got, text)
				}
			}
			refs = resolve("USE lake.mall; CREATE TEMPORARY VIEW v AS SELECT * FROM v; SELECT * FROM v; USE other; SELECT * FROM v; SELECT * FROM mall.v")
			if len(refs[1]) != 2 || refs[1][1].Temporary || !refs[2][0].Temporary || refs[4][0].Temporary != (kind == engine.Spark) || refs[5][0].Temporary != (kind == engine.Flink) {
				t.Fatal(refs)
			}
			refs = resolve("INSERT INTO dst SELECT * FROM dst")
			if len(refs[0]) != 2 || refs[0][0].Resource.Schema != "" || refs[0][0].Resource.Database != "" || !slices.Equal(refs[0][0].Actions, []analysis.StatementType{analysis.Insert}) || len(refs[0][1].Actions) != 0 {
				t.Fatal(refs)
			}
			stmt, err := e.Parse("SELECT * FROM t")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if got, err := e.TableReferences(ctx, analysis.QuerySpanRequest{}, stmt); !errors.Is(err, context.Canceled) || got != nil {
				t.Fatal(got, err)
			}
		})
	}
}

func BenchmarkSQLReferences(b *testing.B) {
	for _, kind := range []engine.Kind{engine.Spark, engine.Flink} {
		e, ok := Capability[referenceEngine](kind)
		if !ok {
			b.Fatal(kind)
		}
		for _, tc := range []struct{ name, sql string }{
			{"CTE", "WITH t AS (SELECT id FROM lake.db.orders) SELECT t.id FROM t JOIN lake.db.items i ON i.id=t.id"},
			{"Wide", "SELECT " + strings.Repeat("a + b, ", 499) + "a FROM lake.db.orders"},
		} {
			b.Run(kind.String()+"/"+tc.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					stmts, err := e.Parse(tc.sql)
					if err != nil {
						b.Fatal(err)
					}
					if _, err = e.TableReferences(b.Context(), analysis.QuerySpanRequest{}, stmts); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
