package parser

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bytebase/omni/enginetest/fuzz"
)

func TestFlinkDecisions(t *testing.T) {
	b, err := os.ReadFile("../../testdata/dialects/cases.tsv")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		row := strings.SplitN(line, "\t", 3)
		if len(row) != 3 {
			t.Fatalf("invalid row %q", line)
		}
		r, err := Parse(row[2])
		if (err == nil && len(r.Statements) == 1) != (row[1] == "accept") {
			t.Errorf("%s: want %s, got %v", row[2], row[1], err)
		}
	}
}

func roles(sql string, stmt Statement) []string {
	var names []string
	for _, n := range stmt.Names {
		role := "read "
		if n.Write {
			role = "write "
		}
		names = append(names, role+sql[n.Start:n.End])
	}
	return names
}

func TestStatementSet(t *testing.T) {
	const sql = "EXECUTE STATEMENT SET BEGIN INSERT INTO a SELECT CASE WHEN id=1 THEN '字;' ELSE 'y' END FROM src; /* ; */ INSERT INTO b SELECT * FROM b JOIN dim ON b.id=dim.id; END; SELECT * FROM t;"
	segments := Split(sql)
	if len(segments) != 2 || segments[0].Text+segments[1].Text != sql {
		t.Fatal(segments)
	}
	r, err := Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Statements) != 2 || len(r.Statements[0].Inserts) != 2 {
		t.Fatal(r)
	}
	set := r.Statements[0]
	if sql[set.End-3:set.End] != "END" {
		t.Fatal(set.Loc)
	}
	for i, want := range [][]string{{"write a", "read src"}, {"write b", "read b", "read dim"}} {
		child := set.Inserts[i]
		if !strings.HasPrefix(sql[child.Start:child.End], "INSERT INTO") || sql[child.End] != ';' {
			t.Fatal(child)
		}
		if got := roles(sql, child); !slices.Equal(got, want) {
			t.Errorf("insert %d: %v, want %v", i, got, want)
		}
	}
	if got := roles(sql, r.Statements[1]); !slices.Equal(got, []string{"read t"}) {
		t.Fatal(got)
	}
}

func TestRelations(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		want []string
	}{
		{"WITH t AS (SELECT * FROM t) SELECT * FROM t", []string{"read t"}},
		{"WITH x AS (SELECT * FROM src) SELECT * FROM x JOIN db.x AS y ON x.id=y.id", []string{"read src", "read db.x"}},
		{"SELECT * FROM (WITH v AS (SELECT * FROM t) SELECT * FROM v) q JOIN v ON v.id=q.id", []string{"read t", "read v"}},
		{"INSERT INTO sink_t SELECT * FROM TABLE(TUMBLE(TABLE events,DESCRIPTOR(ts),INTERVAL '1' MINUTE))", []string{"write sink_t", "read events"}},
		{"SELECT o.id FROM orders o JOIN rates FOR SYSTEM_TIME AS OF o.proc_time AS r ON o.id=r.id", []string{"read orders", "read rates"}},
		{"CREATE TEMPORARY VIEW v AS SELECT * FROM src WHERE EXISTS (SELECT 1 FROM dim)", []string{"write v", "read src", "read dim"}},
		{"MERGE INTO dst USING src ON dst.id=src.id WHEN MATCHED THEN UPDATE SET v=(SELECT max(v) FROM aux)", []string{"write dst", "read src", "read aux"}},
		{"SELECT SUM(v) FILTER (WHERE id IN (SELECT id FROM dim)) FROM t", []string{"read dim", "read t"}},
		{"SELECT * FROM orders o, LATERAL TABLE(split_words(o.txt)) AS w(word)", []string{"read orders"}},
		{"CREATE TABLE t LIKE src (EXCLUDING OPTIONS)", []string{"write t", "read src"}},
		{"SELECT * FROM `中文`.`a;b`", []string{"read `中文`.`a;b`"}},
		{"SELECT f(SELECT id FROM lake.db.src).x FROM other_t", []string{"read lake.db.src", "read other_t"}},
		{"SELECT * FROM TABLE(f(TABLE lake.db.src))", []string{"read lake.db.src"}},
		{"WITH c AS (SELECT * FROM src) SELECT f(TABLE c) FROM t", []string{"read src", "read t"}},
		{"SELECT id FROM t WHERE id = ANY (SELECT id FROM dim)", []string{"read t", "read dim"}},
		{"EXPLAIN INSERT INTO t SELECT * FROM src", []string{"write t", "read src"}},
		{"INSERT INTO dst (a,b.c) SELECT x,y FROM src", []string{"write dst", "read src"}},
		{"REPLACE TABLE dst AS SELECT * FROM src", []string{"write dst", "read src"}},
		{"SELECT * FROM orders PIVOT (sum(cost) FOR category IN (1, 2)) p", []string{"read orders"}},
	} {
		r, err := Parse(tc.sql)
		if err != nil {
			t.Errorf("%s: %v", tc.sql, err)
			continue
		}
		if got := roles(tc.sql, r.Statements[0]); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q want %q", tc.sql, got, tc.want)
		}
	}
}

func TestDepth(t *testing.T) {
	_, err := Parse("SELECT " + strings.Repeat("(", maxNestingDepth+1) + "1")
	var pe *ParseError
	if !errors.As(err, &pe) || !strings.Contains(pe.Message, "deep") {
		t.Fatalf("expected depth error, got %v", err)
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"SELECT 1", "INSERT INTO t SELECT * FROM t", "WITH t AS (SELECT 1) SELECT * FROM t", "CREATE VIEW v AS SELECT * FROM s", "EXECUTE STATEMENT SET BEGIN INSERT INTO a SELECT * FROM b; END;"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		tree, err := Parse(sql)
		fuzz.Error[*ParseError](t, err, sql)
		fuzz.Tree(t, tree, sql)
		Statements(sql, func(seg Segment, stmt *Statement, err error) bool {
			fuzz.Error[*ParseError](t, err, sql)
			single, wantErr := Parse(seg.Text)
			if (err == nil) != (wantErr == nil) {
				t.Fatalf("segment %q: script error %v, standalone %v", seg.Text, err, wantErr)
			}
			if err == nil && (len(single.Statements) != 1 || !reflect.DeepEqual(*stmt, single.Statements[0])) {
				t.Fatalf("different node for %q", seg.Text)
			}
			return true
		})
		var end int
		for _, seg := range Split(sql) {
			if seg.ByteStart != end || seg.ByteEnd <= end || sql[end:seg.ByteEnd] != seg.Text {
				t.Fatalf("bad segment %+v", seg)
			}
			end = seg.ByteEnd
		}
		if end != len(sql) {
			t.Fatal("incomplete split")
		}
	})
}

func BenchmarkParse(b *testing.B) {
	for _, tc := range []struct{ name, sql string }{
		{"Select", "select id, name from lake.sales.orders where id = 42"},
		{"CTE", "WITH t AS (SELECT id FROM orders) SELECT t.id FROM t JOIN items i ON i.id = t.id"},
		{"Wide", "SELECT " + strings.Repeat("a + b, ", 499) + "a FROM orders"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Parse(tc.sql); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Editors send prefixes that can end inside a quoted name, a comment,
// a multibyte rune, or an unfinished production.
func TestTruncatedStatements(t *testing.T) {
	b, err := os.ReadFile("../../testdata/dialects/cases.tsv")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		sql := strings.SplitN(line, "\t", 3)[2]
		for i := 0; i < len(sql); i++ {
			prefix := sql[:i]
			tree, err := Parse(prefix)
			fuzz.Error[*ParseError](t, err, prefix)
			fuzz.Tree(t, tree, prefix)
			end := 0
			for _, seg := range Split(prefix) {
				if seg.ByteStart != end || seg.ByteEnd <= end || seg.ByteEnd > i || prefix[end:seg.ByteEnd] != seg.Text {
					t.Fatalf("invalid segment for %q: %+v", prefix, seg)
				}
				end = seg.ByteEnd
			}
			if end != i {
				t.Fatalf("lost bytes in %q", prefix)
			}
		}
	}
}

func TestAliasOccurrences(t *testing.T) {
	const sql = "SELECT * FROM lake.sales.orders AS o WHERE EXISTS (SELECT 1 FROM lake.crm.users o WHERE o.id=1); SELECT * FROM orders AS `订单`"
	tree, err := Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	first, second := tree.Statements[0].Names, tree.Statements[1].Names
	if len(first) != 2 || first[0].Alias != "o" || first[1].Alias != "o" || first[0].Parts[2] != "orders" || first[1].Parts[2] != "users" {
		t.Fatal(first)
	}
	if len(second) != 1 || second[0].Alias != "订单" {
		t.Fatal(second)
	}
}

func TestExplainStatementSet(t *testing.T) {
	const body = "STATEMENT SET BEGIN INSERT INTO a SELECT * FROM src; INSERT INTO b SELECT * FROM dim; END"
	for _, prefix := range []string{"EXPLAIN ", "EXPLAIN PLAN FOR ", "EXPLAIN CHANGELOG_MODE, JSON_EXECUTION_PLAN "} {
		sql := prefix + body
		segments := Split(sql + "; SELECT 1")
		if len(segments) != 2 || segments[0].Text != sql+";" {
			t.Fatalf("bad split: %v", segments)
		}
		r, err := Parse(sql)
		if err != nil {
			t.Fatal(err)
		}
		stmt := r.Statements[0]
		if stmt.Kind != "EXPLAIN" || len(stmt.Inserts) != 2 || !slices.Equal(roles(sql, stmt.Inserts[1]), []string{"write b", "read dim"}) {
			t.Fatal(stmt)
		}
	}
}

func TestStatementBindings(t *testing.T) {
	const sql = "CREATE TEMPORARY TABLE raw_events (id INT) WITH ('connector'='datagen'); CREATE TEMPORARY VIEW v AS SELECT * FROM raw_events; EXECUTE STATEMENT SET BEGIN INSERT OVERWRITE a SELECT * FROM v; INSERT INTO b SELECT * FROM dim; END; DROP TEMPORARY VIEW v; SELECT * FROM db.v"
	r, err := Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Statements) != 5 {
		t.Fatal(r)
	}
	for i, stmt := range r.Statements {
		if stmt.Temporary != (i == 0 || i == 1 || i == 3) {
			t.Fatal(stmt)
		}
	}
	if !slices.Equal(roles(sql, r.Statements[1]), []string{"write v", "read raw_events"}) {
		t.Fatal(r.Statements[1])
	}
	branches := r.Statements[2].Inserts
	if len(branches) != 2 {
		t.Fatal(branches)
	}
	for i, b := range branches {
		if len(b.Names) != 2 || !b.Names[0].Write || b.Names[0].Overwrite != (i == 0) || b.Names[1].Overwrite {
			t.Fatal(b)
		}
	}
	if !slices.Equal(roles(sql, r.Statements[4]), []string{"read db.v"}) {
		t.Fatal(r.Statements[4])
	}
}

func TestDMLAliases(t *testing.T) {
	for _, sql := range []string{
		"MERGE INTO dst d USING src s ON d.id=s.id WHEN MATCHED THEN UPDATE SET v=s.v",
		"UPDATE dst AS d SET v=(SELECT max(v) FROM src s)",
		"DELETE FROM dst d WHERE id IN (SELECT id FROM src s)",
	} {
		r, err := Parse(sql)
		if err != nil {
			t.Fatal(err)
		}
		refs := r.Statements[0].Names
		if len(refs) != 2 || refs[0].Alias != "d" || !refs[0].Write || refs[1].Alias != "s" || refs[1].Write {
			t.Errorf("%s: %+v", sql, refs)
		}
	}
}
