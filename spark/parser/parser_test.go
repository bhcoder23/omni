package parser

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/bytebase/omni/enginetest/fuzz"
)

func TestSparkDecisions(t *testing.T) {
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
		if (err == nil && len(r.Statements) == 1) != (row[0] == "accept") {
			t.Errorf("%s: want %s, got %v", row[2], row[0], err)
		}
	}
}

func TestNameRoles(t *testing.T) {
	for _, tc := range []struct {
		sql   string
		names []string
	}{
		{"FROM src INSERT INTO sink_a SELECT id INSERT INTO sink_b SELECT name", []string{"read src", "write sink_a", "write sink_b"}},
		{"INSERT INTO t SELECT * FROM t", []string{"write t", "read t"}},
		{"WITH t AS (SELECT * FROM t) INSERT OVERWRITE TABLE dest SELECT * FROM t", []string{"read t", "write dest"}},
		{"WITH a AS (SELECT * FROM b), b AS (SELECT * FROM c) SELECT * FROM a JOIN b ON a.id=b.id", []string{"read b", "read c"}},
		{"SELECT * FROM (WITH v AS (SELECT * FROM t) SELECT * FROM v) q JOIN v ON v.id=q.id", []string{"read t", "read v"}},
		{"CREATE TABLE dst USING parquet AS SELECT * FROM src", []string{"write dst", "read src"}},
		{"CREATE TABLE dst LIKE src", []string{"write dst", "read src"}},
		{"CREATE OR REPLACE TEMP VIEW v AS SELECT * FROM src", []string{"write v", "read src"}},
		{"MERGE INTO t USING u ON t.id=u.id WHEN MATCHED THEN DELETE", []string{"write t", "read u"}},
		{"INSERT INTO IDENTIFIER('dst') SELECT * FROM IDENTIFIER('src')", []string{"write IDENTIFIER('dst')", "read IDENTIFIER('src')"}},
		{"INSERT INTO IDENTIFIER(:dst) SELECT * FROM IDENTIFIER(:src)", []string{"write dynamic IDENTIFIER(:dst)", "read dynamic IDENTIFIER(:src)"}},
		{"SELECT * FROM src WHERE id IN (SELECT id FROM dim)", []string{"read src", "read dim"}},
		{"INSERT INTO dst SELECT * FROM (SELECT * FROM src) a", []string{"write dst", "read src"}},
		{"SELECT c FROM UNION SELECT a FROM t", []string{"read t"}},
		{"SELECT * FROM values WITH(k='v')", []string{}},
		{"SELECT IDENTIFIER('a').b FROM lake.t", []string{"read lake.t"}},
		{"CREATE TABLE dst LIKE db.src", []string{"write dst", "read db.src"}},
		{"SELECT * FROM t WHERE k IN (SELECT 'x' FROM dim)", []string{"read t", "read dim"}},
		{"MERGE INTO t AS USING USING s ON true WHEN MATCHED THEN DELETE", []string{"write t", "read USING"}},
		{"SELECT DISTINCT * EXCEPT (SELECT * FROM b)", []string{"read b"}},
	} {
		r, err := Parse(tc.sql)
		if err != nil {
			t.Errorf("%s: %v", tc.sql, err)
			continue
		}
		var names []string
		for _, n := range r.Names {
			if n.Kind != NameTable {
				continue
			}
			role := "read "
			if n.Write {
				role = "write "
			}
			if n.Dynamic {
				role += "dynamic "
			}
			if n.Dynamic != (len(n.Parts) == 0) {
				t.Errorf("inconsistent name %v", n)
			}
			names = append(names, role+tc.sql[n.Loc.Start:n.Loc.End])
		}
		if !slices.Equal(names, tc.names) {
			t.Errorf("%s: got %q want %q", tc.sql, names, tc.names)
		}
	}
}

func TestScriptScopes(t *testing.T) {
	const sql = "WITH t AS (SELECT '文;字' FROM src) INSERT INTO dst SELECT * FROM t; /* ; */ INSERT INTO archive SELECT * FROM t;"
	r, err := Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Statements) != 2 || len(Split(sql)) != 2 {
		t.Fatalf("bad split: %v", r)
	}
	for i, want := range [][]string{{"src", "dst"}, {"archive", "t"}} {
		stmt := r.Statements[i].(*ParsedStmt)
		if len(stmt.Names) != len(want) {
			t.Fatalf("statement %d: %+v", i, stmt.Names)
		}
		for j, n := range stmt.Names {
			if n.Loc.Start < stmt.Loc.Start || n.Loc.End > stmt.Loc.End || sql[n.Loc.Start:n.Loc.End] != want[j] {
				t.Errorf("statement %d: %+v", i, n)
			}
		}
	}
}

func TestDepth(t *testing.T) {
	_, err := Parse("SELECT " + strings.Repeat("NOT ", maxNestingDepth+1) + "TRUE")
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("want nesting error, got %v", err)
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"SELECT 1", "INSERT INTO t SELECT * FROM t", "WITH t AS (SELECT 1) SELECT * FROM t", "CREATE VIEW v AS SELECT * FROM s", "FROM a INSERT INTO b SELECT *"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		tree, err := Parse(sql)
		fuzz.Error[*ParseError](t, err, sql)
		fuzz.Tree(t, tree, sql)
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

func TestMultiInsertBranchScopes(t *testing.T) {
	const sql = "SELECT * FROM prior; WITH x AS (SELECT * FROM src) FROM x INSERT INTO a SELECT id WHERE id IN (SELECT id FROM dim_a) INSERT INTO b SELECT id WHERE id IN (SELECT id FROM dim_b); SELECT * FROM later"
	r, err := Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	s := r.Statements[1].(*ParsedStmt)
	if len(s.Inserts) != 2 || len(s.SharedNames) != 1 || !slices.Equal(s.SharedNames[0].Parts, []string{"src"}) {
		t.Fatalf("unexpected statement %+v", s)
	}
	for i, branch := range s.Inserts {
		target := []string{"a", "b"}[i]
		if len(branch.Names) != 2 {
			t.Fatalf("branch %d: %+v", i, branch)
		}
		for j, ref := range branch.Names {
			want := []string{target, "dim_" + target}[j]
			if ref.Write != (j == 0) || ref.Loc.Start < branch.Start || ref.Loc.End > branch.End || sql[ref.Loc.Start:ref.Loc.End] != want {
				t.Errorf("branch %d: %+v", i, ref)
			}
		}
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
	first, second := tree.Statements[0].(*ParsedStmt).Names, tree.Statements[1].(*ParsedStmt).Names
	if len(first) != 2 || first[0].Alias != "o" || first[1].Alias != "o" || first[0].Parts[2] != "orders" || first[1].Parts[2] != "users" {
		t.Fatal(first)
	}
	if len(second) != 1 || second[0].Alias != "订单" {
		t.Fatal(second)
	}
}

func TestStatementBindings(t *testing.T) {
	const sql = "CREATE TEMP VIEW orders AS SELECT * FROM orders; INSERT OVERWRITE TABLE dst SELECT * FROM orders; MERGE INTO dst d USING src s ON d.id=s.id WHEN MATCHED THEN UPDATE SET v=s.v"
	r, err := Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Statements) != 3 {
		t.Fatal(r)
	}
	view := r.Statements[0].(*ParsedStmt)
	insert := r.Statements[1].(*ParsedStmt)
	merge := r.Statements[2].(*ParsedStmt)
	if !view.Temporary || view.Global || len(view.Names) != 2 || !view.Names[0].Write || view.Names[1].Write {
		t.Fatal(view)
	}
	if insert.Temporary || len(insert.Names) != 2 || !insert.Names[0].Overwrite || insert.Names[1].Overwrite {
		t.Fatal(insert)
	}
	if len(merge.Names) != 2 || merge.Names[0].Alias != "d" || merge.Names[1].Alias != "s" || merge.Names[0].Overwrite {
		t.Fatal(merge)
	}
}

func TestWithScopeAndExplain(t *testing.T) {
	const sql = "WITH x AS (SELECT * FROM src LIMIT 1 OFFSET 2) SELECT * FROM x; EXPLAIN WITH x AS (SELECT * FROM src) FROM x INSERT INTO a SELECT * INSERT OVERWRITE TABLE b SELECT *; SELECT * FROM x"
	r, err := Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	first := r.Statements[0].(*ParsedStmt)
	if first.LimitLoc != (Loc{}) || first.OffsetLoc != (Loc{}) || len(first.Names) != 1 {
		t.Fatal(first)
	}
	plan := r.Statements[1].(*ParsedStmt)
	inner := plan.Inner.(*ParsedStmt)
	if len(plan.Names) != 3 || len(inner.Names) != 3 || len(inner.SharedNames) != 1 || inner.SharedNames[0].Loc.Start < plan.Loc.Start || len(inner.Inserts) != 2 {
		t.Fatal(inner)
	}
	for i, b := range inner.Inserts {
		if len(b.Names) != 1 || !b.Names[0].Write || b.Names[0].Overwrite != (i == 1) {
			t.Fatal(b)
		}
	}
	last := r.Statements[2].(*ParsedStmt)
	if len(last.Names) != 1 || last.Names[0].Parts[0] != "x" {
		t.Fatal(last)
	}
}

func TestCTEAliasesDoNotEscape(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		want []string
	}{
		{"WITH c AS (SELECT * FROM src) MERGE INTO dst d USING c s ON d.id=s.id WHEN MATCHED THEN DELETE", []string{"", "d"}},
		{"MERGE INTO dst d USING (SELECT * FROM src r) s ON d.id=s.id WHEN MATCHED THEN DELETE", []string{"d", "r"}},
		{"WITH a AS (SELECT * FROM src) SELECT * FROM ```a```", []string{"", ""}},
		{"WITH x AS (SELECT * FROM src) FROM x SELECT *", []string{""}},
	} {
		r, err := Parse(tc.sql)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, ref := range r.Names {
			got = append(got, ref.Alias)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %+v", tc.sql, r.Names)
		}
	}
}
