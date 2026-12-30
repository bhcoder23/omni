#!/bin/sh
set -eu
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mvn -q -B org.apache.maven.plugins:maven-dependency-plugin:3.8.1:build-classpath \
    -Dmdep.outputFile="$work/classpath"
check_native() {
    "$JAVA_HOME/bin/java" -Xmx512m -cp "$(cat "$work/classpath")" Check.java "$@"
}
check_native --keywords > "$work/reserved.txt"
cmp "$work/reserved.txt" ../../flink/parser/reserved.txt
check_native
go run compare.go cases.tsv
if [ "${1:-}" = "--corpus" ]; then
    check_native ../../databricks/parser/testdata/compat.tsv \
        ../../hive/parser/testdata/compat.tsv > "$work/native.tsv"
    go run compare.go "$work/native.tsv"
fi
