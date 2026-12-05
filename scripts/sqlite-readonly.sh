#!/bin/bash
# Read a real existing database, including committed WAL pages; never create one.
sqlite_binary() {
  local project_dir managed_binary
  if [ -n "${MAGICPODCAST_SQLITE_BIN:-}" ]; then
    printf '%s\n' "$MAGICPODCAST_SQLITE_BIN"
    return
  fi
  project_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
  managed_binary="$project_dir/backend/data/tools/sqlite3"
  if [ -x "$managed_binary" ]; then
    printf '%s\n' "$managed_binary"
  else
    command -v sqlite3
  fi
}

sqlite_command() {
  local binary
  binary="$(sqlite_binary)" || return 1
  "$binary" "$@"
}

sqlite_readonly() {
  local database="$1"
  shift
  [ -f "$database" ] || { echo 'Readonly database missing' >&2; return 1; }
  database="$(cd "$(dirname "$database")" && pwd)/$(basename "$database")" || return 1
  database="${database//%/%25}"
  database="${database//\?/%3F}"
  database="${database//#/%23}"
  sqlite_command -bail "file:$database?mode=ro" "$@"
}
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  set -euo pipefail
  [ "$#" -ge 2 ] || { echo 'Usage: sqlite-readonly.sh database SQL' >&2; exit 2; }
  sqlite_readonly "$@"
fi
