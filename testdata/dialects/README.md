# Local SQL dialect comparison

Set JAVA_HOME to JDK 11 and put Maven and Go on PATH. From this directory run
`./check.sh` for the targeted cases or `./check.sh --corpus` to also test the
union of the Databricks and Hive compatibility files. The latter deduplicates
exact SQL text and obtains fresh native verdicts. The compatibility files
supply inputs only. No cluster, table lookup or statement execution is needed.

The two verdicts in cases.tsv come from Spark 3.5.3 SparkSqlParser.parsePlan
and Flink 1.20.1 FlinkSqlParserImpl with the default Flink conformance and
Java lexical rules. Flink parses a statement list and requires exactly one
top-level statement, as in ParserImpl.parse. The extended client commands
and conversion to operations are outside the comparison. Spark builds an
unresolved logical plan. The incomplete FROM examples are intentional.
Acceptance establishes neither name resolution nor authorization.

The Go probe calls each candidate parser directly. Databricks must return
one statement. Hive has a single-statement entry point. A missed statement
was accepted by the native parser and rejected by the candidate. An extra
statement was rejected by the native parser and accepted by the candidate.
Unexpected exceptions on corpus rows are counted separately as unknown.
The Hive and Databricks comparisons are informational.

## Reference points

* [Spark grammar](https://github.com/apache/spark/blob/v3.5.3/sql/api/src/main/antlr4/org/apache/spark/sql/catalyst/parser/SqlBaseParser.g4)
  defines insertInto, multiInsertQueryBody and temporalClause.
  [AstBuilder](https://github.com/apache/spark/blob/v3.5.3/sql/catalyst/src/main/scala/org/apache/spark/sql/catalyst/parser/AstBuilder.scala)
  constructs a separate plan for each multi-insert branch. Preserve both
  read and write positions when the target is also a source. The current
  Databricks Names list does not distinguish them. Its multi-insert statement
  has no single Target, and dynamic IDENTIFIER expressions can leave Names empty.
* [Flink parser extensions](https://github.com/apache/flink/blob/release-1.20.1/flink-table/flink-sql-parser/src/main/codegen/includes/parserImpls.ftl)
  add watermarks, table metadata and statement sets to Calcite. SqlStatementSet
  consumes one or more terminated inserts before END. Splitting at each
  semicolon loses the unit that the
  [Flink entry point](https://github.com/apache/flink/blob/release-1.20.1/flink-table/flink-table-planner/src/main/java/org/apache/flink/table/planner/delegation/ParserImpl.java)
  accepts.

## Go experiments

The Spark parser is a mechanical derivative of Omni's Databricks parser at
e3b0eaeba, with a Spark 3.5.3 statement grammar. Inspect the Names slice on
each ParsedStmt. Each occurrence keeps its byte span, so a table written
and read in one statement has distinct entries. A single literal in IDENTIFIER is parsed as a multipart name.
Other expressions remain Dynamic with no resolved parts. Spark 3.5.3 distinguishes a
field access on an expression from a multipart relation name. A dynamic
name may stand for the whole relation but cannot be one part of it.

For a multi-insert, SharedNames contains the WITH and FROM occurrences,
and each Inserts entry contains only its local references. Combine these
slices for a conservative branch dependency list. A shared CTE definition
can be unused by an individual branch. The collector does not expand views.

The Flink parser targets a subset of Flink 1.20.1. Statement.Inserts groups
the child statements of EXECUTE and EXPLAIN STATEMENT SET. The latter
has Kind EXPLAIN and describes the enclosed plan. A write occurrence
there identifies the planned sink. Each child has its own Names
and absolute byte span. The keyword snapshot comes from the planner's
FlinkSqlParserImpl metadata. The native script checks it on every run.
The parser does not resolve catalog objects, validate connectors or run
Calcite's SQL-to-operation conversion. Expression, DDL, utility statement and
table function coverage is partial. Function arguments that contain a
query reuse the regular query parser and CTE scope. The parser records
underlying table occurrences, without constructing a full expression tree.

Both parsers attach a direct physical table alias to its occurrence.
Different query levels can use the same alias. These annotations alone
do not resolve columns or provide cursor-visible completion scopes.

The fork registers both analysis engines for parsing, diagnostics, statement
ranges, classification and table references. Neither implements AccessResolver.
Do not authorize SQL from these results. The native suite compares syntax decisions. The Go tests
separately check object roles, visibility and byte ranges.

From the repository root run

```sh
go test -race ./spark/... ./flink/... ./engines
go test ./engines -run TestSQLReferences -bench BenchmarkSQLReferences -benchmem
go test -p 1 ./spark/parser ./flink/parser -run '^$' -bench BenchmarkParse -benchmem
```

The targeted suite fails on a change in either native or corresponding Go
decision. The larger suite fails on any disagreement with a known native
decision and prints up to 20 examples. Native exceptions outside the normal
syntax error path count as unknown and are excluded from both accepted and
rejected totals. No comparison rewrites the fixtures. The larger corpus
comes from Databricks and Hive and does not estimate production coverage.

## Script and dependency checks

Read each statement's Names in isolation. Write marks a target occurrence.
Overwrite additionally identifies INSERT OVERWRITE on that sink, including
when adjacent branches use INSERT INTO. Neither flag describes individual
MERGE actions. MergeActions preserves the actions in WHEN order. An alias on a derived table belongs to the query result,
so it does not replace the alias on a nested physical source.

Temporary records explicit temporary declarations. Spark Global marks a
global temporary view. Flink also preserves TEMPORARY on DROP. The parser
keeps subsequent references as written, since resolving a session object
requires catalog and session state. For example, in
`CREATE TEMP VIEW v AS SELECT * FROM v; SELECT * FROM v`, the first read
precedes the declaration and the second follows it. A consumer must resolve
these in order and must not globally discard every occurrence of v.

EXPLAIN describes a plan. Its nested insert targets do not imply execution.
The Spark Inner statement has its own Names and multi-insert branches.
The Flink statement set keeps the branch slices on the EXPLAIN statement.

Pass Engine.Parse results directly to Engine.TableReferences. The resolver
keeps one result per statement and returns script-relative byte ranges.
For a table-specific SHOW or DESCRIBE, the reference identifies the object
being inspected. It is not evidence that rows were read. SHOW TABLES and
CREATE DATABASE have no table reference. Classify statements separately.
A missing schema after a catalog switch stays empty until USE sets it.
A dynamic Spark IDENTIFIER may produce an analysis error even for valid SQL.

## Lean Go module

Run `scripts/export-sql.sh /path/to/new-directory` from the source checkout.
It uses Go's package graph to copy the runtime sources and embedded files
for Spark and Flink analysis and Trino analysis and completion, plus LICENSE.
It builds the result with Go 1.25.7. Run tests on the source checkout.
The export keeps the upstream module path so consumers can pin the fork
with a versioned module replacement. Update the export from source, never
edit generated snapshots.
