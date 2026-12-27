#!/bin/bash
# Schema and application compatibility across the release immediately before
# #854, the candidate, the previous release again, and the candidate again.
set -euo pipefail
cd "$(dirname "$0")/.."
parent=9c5adbbfe709d4d822c84c35283fcd43ea9c2cee
root="$(mktemp -d "${TMPDIR:-/tmp}/patrol-upgrade.XXXXXX")"
trap 'rm -rf "$root"' EXIT
export TZ=Asia/Shanghai
fixture=internal/workflow/testdata/patrol-upgrade
git archive "$parent" backend | tar -xf - -C "$root"
mkdir -p "$root/backend/$fixture"
cp "backend/$fixture/main.go" "$root/backend/$fixture/main.go"
go -C "$root/backend" build -o "$root/previous" "./$fixture"
go -C backend build -o "$root/candidate" "./$fixture"
cd "$root"
touch .patrol-fixture-root
unset PATROL_COMPARE_OLD
./previous 0
mkdir compare
cp isolated.db .patrol-fixture-root compare/
(cd compare && PATROL_COMPARE_OLD=1 ../previous 2)
./candidate 2
./previous 5
./candidate 6
