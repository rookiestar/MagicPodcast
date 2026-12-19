#!/usr/bin/env bash
# Run an approved production deploy or rollback against the persistent
# production checkout, never against the GitHub Actions workspace.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

usage() {
  cat <<'EOF'
用法:
  ./scripts/production-deploy.sh deploy <40位 main SHA> [--dry-run]
  ./scripts/production-deploy.sh rollback [--dry-run]

环境变量:
  MAGICPODCAST_PRODUCTION_DIR  固定生产项目目录（必填）
  MAGICPODCAST_RELEASE_ROOT     发布产物目录，默认 <项目目录>/.magicpodcast-releases
EOF
}

fail() {
  printf 'production deploy failed: %s\n' "$1" >&2
  exit 1
}

ACTION="${1:-}"
shift || true
DRY_RUN=false
TARGET_SHA=""

case "$ACTION" in
  deploy)
    TARGET_SHA="${1:-}"
    shift || true
    ;;
  rollback)
    ;;
  --help|-h|"")
    usage
    exit 0
    ;;
  *)
    usage >&2
    exit 2
    ;;
esac

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dry-run)
      DRY_RUN=true
      ;;
    *)
      usage >&2
      exit 2
      ;;
  esac
  shift
done

PROJECT_DIR="${MAGICPODCAST_PRODUCTION_DIR:-}"
[ -n "$PROJECT_DIR" ] || fail "MAGICPODCAST_PRODUCTION_DIR is required"
[[ "$PROJECT_DIR" = /* ]] || fail "production directory must be an absolute path"

GIT_BIN="${MAGICPODCAST_GIT_BIN:-git}"
CURL_BIN="${MAGICPODCAST_CURL_BIN:-curl}"
RELEASE_ROOT="${MAGICPODCAST_RELEASE_ROOT:-$PROJECT_DIR/.magicpodcast-releases}"
CURRENT_FILE="$RELEASE_ROOT/current.env"
SOURCE_STATE_FILE="$RELEASE_ROOT/source-state.env"
LOCK_DIR="${MAGICPODCAST_DEPLOY_LOCK_DIR:-/tmp/magicpodcast-production-deploy.lock}"
export MAGICPODCAST_DEPLOY_LOCK_DIR="$LOCK_DIR"
# This wrapper runs from the Actions checkout while PROJECT_DIR points at the
# persistent production checkout, so source the protocol from this checkout.
source "$SCRIPT_DIR/production-maintenance.sh"

git_at() {
  "$GIT_BIN" -C "$PROJECT_DIR" "$@"
}

require_project() {
  [ -d "$PROJECT_DIR" ] || fail "production directory does not exist: $PROJECT_DIR"
  git_at rev-parse --show-toplevel >/dev/null 2>&1 || fail "production directory is not a Git worktree"
  [ -x "$PROJECT_DIR/scripts/release.sh" ] || fail "release.sh is missing or not executable"
  [ -x "$PROJECT_DIR/scripts/restart.sh" ] || fail "restart.sh is missing or not executable"
}

ensure_clean_worktree() {
  local status
  status="$(git_at status --porcelain=v1 --untracked-files=all)"
  [ -z "$status" ] || {
    printf '%s\n' "$status" >&2
    fail "production checkout has tracked or non-ignored changes"
  }
}

normalize_sha() {
  printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

ensure_full_sha() {
  local sha="$1"
  [[ "$sha" =~ ^[0-9a-fA-F]{40}$ ]] || fail "deploy target must be a full 40-character commit SHA"
  sha="$(normalize_sha "$sha")"
  git_at cat-file -e "$sha^{commit}" 2>/dev/null || fail "commit is not available in the production checkout: $sha"
  printf '%s\n' "$sha"
}

validate_main_sha() {
  local sha="$1"
  [[ "$sha" =~ ^[0-9a-fA-F]{40}$ ]] || fail "deploy target must be a full 40-character commit SHA"
  sha="$(normalize_sha "$sha")"
  git_at fetch --no-tags origin main >/dev/null
  git_at cat-file -e "origin/main^{commit}" 2>/dev/null || fail "origin/main is unavailable after fetch"
  git_at cat-file -e "$sha^{commit}" 2>/dev/null || fail "commit is not available after fetching origin/main: $sha"
  git_at merge-base --is-ancestor "$sha" origin/main ||
    fail "deploy target is not an ancestor of origin/main: $sha"
  printf '%s\n' "$sha"
}

manifest_value() {
  local key="$1"
  local file="$2"
  [ -f "$file" ] || return 0
  awk -F= -v key="$key" '$1 == key { sub(/^[^=]*=/, ""); print; exit }' "$file"
}

write_source_state() {
  local previous_sha="$1"
  local current_sha="$2"
  local tmp
  mkdir -p "$RELEASE_ROOT"
  umask 077
  tmp="$(mktemp "$SOURCE_STATE_FILE.tmp.XXXXXX")"
  cat > "$tmp" <<EOF
previous_source_sha=$previous_sha
current_source_sha=$current_sha
updated_at=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
EOF
  mv "$tmp" "$SOURCE_STATE_FILE"
}

read_source_state() {
  local key="$1"
  manifest_value "$key" "$SOURCE_STATE_FILE"
}

restore_source() {
  local sha="$1"
  git_at cat-file -e "$sha^{commit}" 2>/dev/null || fail "source recovery commit is unavailable: $sha"
  git_at checkout --detach "$sha" >/dev/null
}

MAINTENANCE_STARTED=false

acquire_lock() {
  production_maintenance_begin "$ACTION" ||
    fail "another production maintenance window is already running: $LOCK_DIR"
  MAINTENANCE_STARTED=true
}

release_lock() {
  if [ "$MAINTENANCE_STARTED" != true ] &&
    [ "$MAGICPODCAST_MAINTENANCE_OWNERSHIP" != owned ]; then
    return 0
  fi
  if ! production_maintenance_finish; then
    printf 'production maintenance lock release failed: %s\n' "$LOCK_DIR" >&2
    return 1
  fi
  MAINTENANCE_STARTED=false
}

export_production_environment() {
  export MAGICPODCAST_PROJECT_DIR="$PROJECT_DIR"
  export MAGICPODCAST_RELEASE_ROOT="$RELEASE_ROOT"
  export MAGICPODCAST_DEPLOY_LOCK_DIR="$LOCK_DIR"
  export MAGICPODCAST_DATA_PROFILE=production
  export MAGICPODCAST_PRODUCTION_PROFILE_CONFIRM=I_UNDERSTAND_THIS_USES_PRODUCTION_DATA
  export MAGICPODCAST_SERVER_MODE=release
  export MAGICPODCAST_DATABASE_DEBUG=false
}

run_release_dry_run() {
  export_production_environment
  (cd "$PROJECT_DIR" && "$PROJECT_DIR/scripts/release.sh" --dry-run)
}

run_release() {
  export_production_environment
  if [ "${MAGICPODCAST_ROLLING_RELEASE:-false}" = true ] || [ -f "$RELEASE_ROOT/rolling-targets.json" ]; then
    (cd "$PROJECT_DIR" && node scripts/rolling-production.mjs deploy)
  else
    (cd "$PROJECT_DIR" && "$PROJECT_DIR/scripts/restart.sh" --prod)
  fi
}

run_rollback() {
  export_production_environment
  if [ -f "$RELEASE_ROOT/rolling-targets.json" ]; then
    (cd "$PROJECT_DIR" && node scripts/rolling-production.mjs rollback)
  else
    (cd "$PROJECT_DIR" && "$PROJECT_DIR/scripts/release.sh" --rollback)
  fi
}

verify_production_health() {
  local release_id frontend_build_id health
  if [ -f "$RELEASE_ROOT/rolling-targets.json" ]; then
    (cd "$PROJECT_DIR" && node scripts/rolling-production.mjs verify)
    return
  fi
  release_id="$(manifest_value release_id "$CURRENT_FILE")"
  frontend_build_id="$(manifest_value frontend_build_id "$CURRENT_FILE")"
  [ -n "$release_id" ] || fail "current release metadata has no release_id"
  [ -n "$frontend_build_id" ] || fail "current release metadata has no frontend_build_id"
  health="$("$CURL_BIN" --fail --silent --show-error --max-time 10 http://127.0.0.1:8080/health)" ||
    fail "production /health is unavailable"
  printf '%s\n' "$health" | grep -Fq '"status":"ok"' || fail "production /health is not ok"
  printf '%s\n' "$health" | grep -Fq "\"release_id\":\"$release_id\"" ||
    fail "production /health release_id does not match current.env"
  printf '%s\n' "$health" | grep -Fq "\"frontend_build_id\":\"$frontend_build_id\"" ||
    fail "production /health frontend_build_id does not match current.env"
  printf '%s\n' "$health" | grep -Fq '"build_mode":"release"' ||
    fail "production /health is not release mode"
  printf '%s\n' "$health" | grep -Fq '"data_profile":"production"' ||
    fail "production /health is not using production data profile"
  "$CURL_BIN" --fail --silent --show-error --max-time 10 http://127.0.0.1:3000 >/dev/null ||
    fail "production frontend is unavailable"
  printf '%s\n' "$health"
}

capture_diagnostic() {
  MAGICPODCAST_RELEASE_ROOT="$RELEASE_ROOT" \
  MAGICPODCAST_PROJECT_DIR="$PROJECT_DIR" \
  MAGICPODCAST_DIAGNOSTICS_DIR="${MAGICPODCAST_DIAGNOSTICS_DIR:-$RELEASE_ROOT/diagnostics/managed-$$}" \
  DEPLOY_SHA="$TARGET_SHA" \
    node "$SCRIPT_DIR/release-diagnostics.mjs" "$1" "$2" ||
    printf 'diagnostic_capture=unavailable\n' >&2
}

ORIGINAL_SOURCE_SHA=""
SOURCE_SWITCHED=false
RELEASE_SUCCEEDED=false
OPERATION_SUCCEEDED=false

finish() {
  local status=$?
  if [ "$ACTION" = deploy ] && [ "$SOURCE_SWITCHED" = true ] && [ "$OPERATION_SUCCEEDED" = false ]; then
    if [ -f "$RELEASE_ROOT/rolling-targets.json" ] &&
      [ "$(jq -r .sha "$RELEASE_ROOT/rolling-targets.json")" = "$TARGET_SHA" ]; then
      printf 'new traffic target is already published; keep its checkout and let the supervisor complete recovery\n' >&2
      write_source_state "$ORIGINAL_SOURCE_SHA" "$TARGET_SHA" || true
      release_lock || status=1
      exit "$status"
    fi
    if [ "$RELEASE_SUCCEEDED" = true ]; then
      capture_diagnostic health failed
      printf 'post-release verification failed; attempting paired artifact rollback\n' >&2
      if ! run_rollback; then
        capture_diagnostic rollback failed
        printf 'paired artifact rollback failed; inspect production before retrying\n' >&2
        status=1
      else
        capture_diagnostic rollback success
      fi
    fi
    printf 'deployment failed; restoring production checkout to %s\n' "$ORIGINAL_SOURCE_SHA" >&2
    if restore_source "$ORIGINAL_SOURCE_SHA"; then
      printf 'production checkout restored\n' >&2
    else
      printf 'production checkout restoration failed; inspect it before the next deploy\n' >&2
      status=1
    fi
  fi
  if ! release_lock; then
    status=1
  fi
  exit "$status"
}

require_project
ensure_clean_worktree
trap finish EXIT
acquire_lock

ORIGINAL_SOURCE_SHA="$(git_at rev-parse HEAD)"

if [ "$ACTION" = deploy ]; then
  TARGET_SHA="$(validate_main_sha "$TARGET_SHA")"
  printf 'deploy target: %s\n' "$TARGET_SHA"
  printf 'production checkout: %s\n' "$PROJECT_DIR"

  restore_source "$TARGET_SHA"
  SOURCE_SWITCHED=true
  # 迁移兼容门：目标 commit 声明的最高迁移版本不得超过生产库当前 schema。
  # 超前即秒拒（构建前），避免新后端启动时 FATAL schema not ready 才失败回滚。
  # 目标树不含迁移清单（如隔离测试夹具仓库）时跳过，不做无依据拦截。
  if git_at cat-file -e "$TARGET_SHA:backend/internal/database/migrate.go" 2>/dev/null; then
    gate_expected="$(git_at show "$TARGET_SHA:backend/internal/database/migrate.go" \
      | grep -oE 'Version:[[:space:]]*[0-9]+' | grep -oE '[0-9]+' | sort -n | tail -1)"
    case "$gate_expected" in
      ''|*[!0-9]*) fail "无法从目标 commit 读取迁移版本（backend/internal/database/migrate.go 无 Version 声明）" ;;
    esac
    gate_db="$PROJECT_DIR/backend/data/magicpodcast.db"
    if [ ! -f "$gate_db" ]; then
      # 环境尚无生产库（如隔离测试夹具）：无可比较对象，跳过；后端自身会兜底校验。
      printf 'migration gate: production database not present; skipped\n'
    else
    gate_current="$("${SQLITE_BIN:-sqlite3}" "file:$gate_db?mode=ro" 'SELECT COALESCE(MAX(version), 0) FROM schema_migrations;' 2>/dev/null)" \
      || gate_current=""
    case "$gate_current" in
      ''|*[!0-9]*) fail "无法只读读取生产库 schema 版本（$gate_db）" ;;
    esac
    if [ "$gate_expected" -gt "$gate_current" ]; then
      fail "目标 commit 需要迁移 $((gate_current + 1))..$gate_expected，生产库当前 schema=$gate_current。请先按流程运行 scripts/migrate-db.sh（需要已验证备份与维护窗口），或改派不含这些迁移的 commit。"
    fi
    printf 'migration gate: target schema %s <= production schema %s\n' "$gate_expected" "$gate_current"
    fi
  else
    printf 'migration gate: no migration manifest in target tree; skipped\n'
  fi
  run_release_dry_run
  gate_db="$PROJECT_DIR/backend/data/magicpodcast.db"
  gate_current="$("${SQLITE_BIN:-sqlite3}" "file:$gate_db?mode=ro" 'SELECT COALESCE(MAX(version), 0) FROM schema_migrations;' 2>/dev/null)" \
    || gate_current=""
  case "$gate_current" in
    ''|*[!0-9]*) fail "无法只读读取生产库 schema 版本（$gate_db）" ;;
  esac
  if [ "$gate_expected" -gt "$gate_current" ]; then
    fail "目标 commit 需要迁移 $((gate_current + 1))..$gate_expected，生产库当前 schema=$gate_current。请先按流程运行 scripts/migrate-db.sh（需要已验证备份与维护窗口），或改派不含这些迁移的 commit。"
  fi
  printf 'migration gate: target schema %s <= production schema %s\n' "$gate_expected" "$gate_current"
  run_release_dry_run
  if [ "$DRY_RUN" = true ]; then
    restore_source "$ORIGINAL_SOURCE_SHA"
    SOURCE_SWITCHED=false
    OPERATION_SUCCEEDED=true
    printf 'dry-run complete; production services were not changed\n'
    exit 0
  fi

  run_release
  RELEASE_SUCCEEDED=true
  verify_production_health
  write_source_state "$ORIGINAL_SOURCE_SHA" "$TARGET_SHA"
  SOURCE_SWITCHED=false
  OPERATION_SUCCEEDED=true
  printf 'production deploy complete\n'
  exit 0
fi

CURRENT_SOURCE_SHA="$(read_source_state current_source_sha)"
PREVIOUS_SOURCE_SHA="$(read_source_state previous_source_sha)"
[ -n "$CURRENT_SOURCE_SHA" ] && [ -n "$PREVIOUS_SOURCE_SHA" ] ||
  fail "source-state.env is missing; run one managed deploy before using the rollback workflow"
[ "$CURRENT_SOURCE_SHA" = "$ORIGINAL_SOURCE_SHA" ] ||
  fail "production checkout HEAD does not match source-state.env"
git_at fetch --no-tags origin main >/dev/null
ensure_full_sha "$PREVIOUS_SOURCE_SHA" >/dev/null
printf 'rollback source: %s -> %s\n' "$CURRENT_SOURCE_SHA" "$PREVIOUS_SOURCE_SHA"
run_release_dry_run
if [ "$DRY_RUN" = true ]; then
  printf 'dry-run complete; production services and checkout were not changed\n'
  exit 0
fi

run_rollback
verify_production_health
restore_source "$PREVIOUS_SOURCE_SHA"
write_source_state "$CURRENT_SOURCE_SHA" "$PREVIOUS_SOURCE_SHA"
OPERATION_SUCCEEDED=true
printf 'production rollback complete\n'
