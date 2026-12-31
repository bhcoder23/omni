#!/usr/bin/env bash
# Build a source-only Go module for clients that need SQL analysis without
# the driver dependencies. Run from a checkout with the full Go toolchain.
set -euo pipefail
out=${1:?usage: export-sql.sh NEW_DIRECTORY}
mkdir "$out"
out=$(cd "$out" && pwd)
cd "$(git rev-parse --show-toplevel)"
cp LICENSE "$out/"
packages=(./spark/analysis ./flink/analysis ./trino/analysis ./trino/completion)
files=$(go list -deps -f '{{if and .Module .Module.Main}}{{.ImportPath}} {{join .GoFiles " "}} {{join .EmbedFiles " "}}{{end}}' "${packages[@]}")
while read -r pkg names; do
    [[ -n "$pkg" ]] || continue
    dir=${pkg#github.com/bytebase/omni/}
    for name in $names; do
        mkdir -p "$out/$(dirname "$dir/$name")"
        cp "$dir/$name" "$out/$dir/$name"
    done
done <<< "$files"
protobuf=$(go list -m -f '{{.Version}}' google.golang.org/protobuf)
cd "$out"
go mod init github.com/bytebase/omni
go mod edit -go=1.25.7 -require="google.golang.org/protobuf@$protobuf"
GOTOOLCHAIN=go1.25.7 go mod tidy
GOTOOLCHAIN=go1.25.7 go build -p 4 ./...
