#!/bin/bash
# Build, verify, switch and roll back one paired MagicPodcast production release.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/production-maintenance.sh"
source "$SCRIPT_DIR/sqlite-readonly.sh"
# 密钥只经环境变量进入后端进程；不进配置文件、日志或发布产物。
[ -f "$SCRIPT_DIR/load-api-keys.sh" ] && source "$SCRIPT_DIR/load-api-keys.sh" || true
PROJECT_DIR="${MAGICPODCAST_PROJECT_DIR:-$(cd "$SCRIPT_DIR/.." && pwd)}"
FRONTEND_DIR="$PROJECT_DIR/frontend"
BACKEND_DIR="$PROJECT_DIR/backend"
DATABASE_PATH="${MAGICPODCAST_RELEASE_DATABASE_PATH:-${MAGICPODCAST_DATABASE_PATH:-$BACKEND_DIR/data/magicpodcast.db}}"
RELEASE_ROOT="${MAGICPODCAST_RELEASE_ROOT:-$PROJECT_DIR/.magicpodcast-releases}"
RELEASE_LOG="${MAGICPODCAST_RELEASE_LOG:-$PROJECT_DIR/logs/release.log}"
CURRENT_FILE="$RELEASE_ROOT/current.env"
PREVIOUS_FILE="$RELEASE_ROOT/previous.env"
BACKEND_PID_FILE="${MAGICPODCAST_BACKEND_PID_FILE:-/tmp/magicpodcast-backend.pid}"
FRONTEND_PID_FILE="${MAGICPODCAST_FRONTEND_PID_FILE:-/tmp/magicpodcast-frontend.pid}"
START_SCRIPT="${MAGICPODCAST_START_SCRIPT:-$PROJECT_DIR/scripts/start.sh}"
STOP_SCRIPT="${MAGICPODCAST_STOP_SCRIPT:-$PROJECT_DIR/scripts/stop.sh}"
GO_BIN="${MAGICPODCAST_GO_BIN:-go}"
NPM_BIN="${MAGICPODCAST_NPM_BIN:-npm}"
NODE_BIN="${MAGICPODCAST_NODE_BIN:-node}"
CURL_BIN="${MAGICPODCAST_CURL_BIN:-curl}"
TEST_MODE="${MAGICPODCAST_RELEASE_TEST_MODE:-false}"
DIAGNOSTIC_PHASE=preflight
DIAGNOSTIC_CAPTURED=false
capture_diagnostic() {
  local expected_release="${ACTIVE_RELEASE_ID:-${RELEASE_ID:-}}"
  local expected_build="${ACTIVE_FRONTEND_ID:-}"
  if [ "$1" = rollback ]; then
    expected_release="${PREVIOUS_ID:-${current_id:-$(manifest_value release_id "$PREVIOUS_FILE")}}"
    expected_build="${PREVIOUS_FRONTEND_ID:-${current_frontend_id:-$(manifest_value frontend_build_id "$PREVIOUS_FILE")}}"
  fi
  MAGICPODCAST_PROJECT_DIR="$PROJECT_DIR" \
  MAGICPODCAST_RELEASE_ROOT="$RELEASE_ROOT" \
  MAGICPODCAST_RELEASE_LOG="$RELEASE_LOG" \
  MAGICPODCAST_DIAGNOSTIC_STAGE="${STAGE:-${ACTIVATE_STAGE:-}}" \
  MAGICPODCAST_DIAGNOSTIC_RELEASE="$expected_release" \
  MAGICPODCAST_DIAGNOSTIC_BUILD="$expected_build" \
  MAGICPODCAST_DIAGNOSTICS_DIR="${MAGICPODCAST_DIAGNOSTICS_DIR:-$RELEASE_ROOT/diagnostics/$$}" \
    "$NODE_BIN" "$SCRIPT_DIR/release-diagnostics.mjs" "$1" "$2" ||
    printf 'diagnostic_capture=unavailable\n' >&2
}
recover_failed_release() {
  capture_diagnostic "$DIAGNOSTIC_PHASE" failed
  DIAGNOSTIC_CAPTURED=true
  if [ "${services_already_stopped:-false}" = true ]; then
    # Never start old artifacts against a committed new schema.
    stop_services || true
    capture_diagnostic rollback not_attempted
    return 1
  fi
  if restore_previous; then
    capture_diagnostic rollback success
  else
    capture_diagnostic rollback failed
  fi
  return 1
}
IMAGE_OPTIMIZER_PATH="/_next/image.webp"
IMAGE_OPTIMIZER_VERIFIER="$PROJECT_DIR/scripts/verify-image-optimizer-build.mjs"
ASSET_PREFIX_VERIFIER="$PROJECT_DIR/scripts/verify-release-asset-prefix.mjs"

for bin_dir in /opt/homebrew/bin /usr/local/bin; do
  if [ -d "$bin_dir" ]; then
    PATH="$bin_dir:$PATH"
  fi
done
export PATH

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

usage() {
  cat <<'EOF'
用法:
  ./scripts/release.sh --prod       构建、验证并切换生产版本
  ./scripts/release.sh --prepare    只构建并验证，不停止当前服务
  ./scripts/release.sh --activate-prepared /absolute/stage
                                    在既有维护窗口内切换已验证 stage
  ./scripts/release.sh --rollback   用单一步骤恢复上一版本
  ./scripts/release.sh --dry-run    只显示目标和当前状态，不写入或停止服务
EOF
}

now() { date -u '+%Y-%m-%dT%H:%M:%SZ'; }

log() {
  local level="$1"
  shift
  mkdir -p "$(dirname "$RELEASE_LOG")"
  printf '%s [%s] %s\n' "$(now)" "$level" "$*" >> "$RELEASE_LOG"
}

record_timing() {
  local phase="$1"
  local started_seconds="$2"
  local duration_seconds=$((SECONDS - started_seconds))
  log INFO "release_timing phase=$phase duration_seconds=$duration_seconds"
  printf 'release_timing phase=%s duration_seconds=%s\n' "$phase" "$duration_seconds" >&2
}

info() { printf '%b%s%b\n' "$GREEN" "$*" "$NC"; }
warn() { printf '%b%s%b\n' "$YELLOW" "$*" "$NC" >&2; }
error() { printf '%b%s%b\n' "$RED" "$*" "$NC" >&2; }

hash_file() {
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    sha256sum "$1" | awk '{print $1}'
  fi
}

manifest_value() {
  local key="$1"
  local file="$2"
  [ -f "$file" ] || return 0
  awk -F= -v key="$key" '$1 == key { sub(/^[^=]*=/, ""); print; exit }' "$file"
}

database_schema_version() {
  [ -f "$DATABASE_PATH" ] || return 1
  command -v sqlite3 >/dev/null 2>&1 || return 1

  local version
  version="$(sqlite_readonly "$DATABASE_PATH" "SELECT COALESCE(MAX(version), 0) FROM schema_migrations;" 2>/dev/null)" || return 1
  [[ "$version" =~ ^[0-9]+$ ]] || return 1
  printf '%s\n' "$version"
}

restore_frontend_tsconfig() {
  local stage="$1"
  local backup="$stage/tsconfig.before-build"
  local next_env_backup="$stage/next-env.before-build"
  if [ -f "$backup" ]; then
    mv "$backup" "$FRONTEND_DIR/tsconfig.json"
  fi
  if [ -f "$next_env_backup" ]; then
    mv "$next_env_backup" "$FRONTEND_DIR/next-env.d.ts"
  fi
}

write_manifest() {
  local file="$1"
  local release_id="$2"
  local frontend_build_id="$3"
  local backend_sha="$4"
  local commit="$5"
  local schema_version="${6:-unknown}"
  local asset_prefix="${7:-}"
  umask 077
  cat > "$file" <<EOF
release_id=$release_id
frontend_build_id=$frontend_build_id
backend_sha256=$backend_sha
commit=$commit
schema_version=$schema_version
asset_prefix=$asset_prefix
created_at=$(now)
EOF
}

write_pointer() {
  local file="$1"
  local release_id="$2"
  local frontend_build_id="$3"
  local backend_sha="$4"
  local artifact_dir="$5"
  local schema_version="${6:-unknown}"
  local asset_prefix="${7:-}"
  umask 077
  cat > "$file" <<EOF
release_id=$release_id
frontend_build_id=$frontend_build_id
backend_sha256=$backend_sha
artifact_dir=$artifact_dir
schema_version=$schema_version
asset_prefix=$asset_prefix
updated_at=$(now)
EOF
}

pid_cwd() {
  local pid="$1"
  lsof -a -p "$pid" -d cwd -Fn 2>/dev/null |
    awk '/^n/ { sub(/^n/, ""); print; exit }'
}

pid_command() {
  local pid="$1"
  ps -p "$pid" -o command= 2>/dev/null || true
}

listener_pid() {
  local port="$1"
  lsof -tiTCP:"$port" -sTCP:LISTEN 2>/dev/null | head -1 || true
}

process_is_expected() {
  local role="$1"
  local pid="$2"
  local expected_cwd="$3"
  local port="$4"
  local command

  [ -n "$pid" ] || return 1
  [ "$(pid_cwd "$pid")" = "$expected_cwd" ] || return 1
  command="$(pid_command "$pid")"
  case "$role" in
    backend) [[ "$command" == *"api"* ]] || return 1 ;;
    frontend) [[ "$command" == *"next-server"* ]] || return 1 ;;
    *) return 1 ;;
  esac
  lsof -nP -a -p "$pid" -iTCP:"$port" -sTCP:LISTEN 2>/dev/null |
    grep -Eq "TCP (127\.0\.0\.1|\[::1\]):$port \(LISTEN\)"
}

verify_current_processes() {
  if [ "$TEST_MODE" = true ]; then
    log INFO "process identity check skipped in explicit test mode"
    return 0
  fi

  local backend_listener frontend_listener
  backend_listener="$(listener_pid 8080)"
  frontend_listener="$(listener_pid 3000)"
  if ! process_is_expected backend "$backend_listener" "$BACKEND_DIR" 8080; then
    error "拒绝切换：8080 当前进程不是可确认的 MagicPodcast 后端"
    log ERROR "process identity check failed for backend"
    return 1
  fi
  if ! process_is_expected frontend "$frontend_listener" "$FRONTEND_DIR" 3000; then
    error "拒绝切换：3000 当前进程不是可确认的 MagicPodcast 前端"
    log ERROR "process identity check failed for frontend"
    return 1
  fi

  if [ -f "$BACKEND_PID_FILE" ] && [ "$(cat "$BACKEND_PID_FILE")" != "$backend_listener" ]; then
    error "拒绝切换：后端 PID 文件与监听者不一致"
    log ERROR "backend pid file does not match listener"
    return 1
  fi
  if [ -f "$FRONTEND_PID_FILE" ] && [ "$(cat "$FRONTEND_PID_FILE")" != "$frontend_listener" ]; then
    error "拒绝切换：前端 PID 文件与监听者不一致"
    log ERROR "frontend pid file does not match listener"
    return 1
  fi
}

wait_for_ports_gone() {
  [ "$TEST_MODE" = true ] && return 0
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    if [ -z "$(listener_pid 8080)" ] && [ -z "$(listener_pid 3000)" ]; then
      return 0
    fi
    sleep 1
  done
  return 1
}

verify_health() {
  local release_id="$1"
  local frontend_build_id="$2"
  local health

  if [ "$TEST_MODE" = true ]; then
    if [ -n "${MAGICPODCAST_RELEASE_TEST_HEALTH_FILE:-}" ]; then
      health="$(cat "$MAGICPODCAST_RELEASE_TEST_HEALTH_FILE")"
      printf '%s\n' "$health" | grep -Fq "release_id=$release_id" || return 1
      printf '%s\n' "$health" | grep -Fq "frontend_build_id=$frontend_build_id" || return 1
      printf '%s\n' "$health" | grep -Fq "build_mode=release" || return 1
      printf '%s\n' "$health" | grep -Fq "data_profile=production" || return 1
    fi
    return 0
  fi

  health="$("$CURL_BIN" --fail --silent --show-error http://127.0.0.1:8080/health 2>/dev/null)" || return 1
  printf '%s\n' "$health" | grep -Fq "\"status\":\"ok\"" || return 1
  printf '%s\n' "$health" | grep -Fq "\"release_id\":\"$release_id\"" || return 1
  printf '%s\n' "$health" | grep -Fq "\"frontend_build_id\":\"$frontend_build_id\"" || return 1
  printf '%s\n' "$health" | grep -Fq "\"build_mode\":\"release\"" || return 1
  printf '%s\n' "$health" | grep -Fq '"data_profile":"production"' || return 1
}

verify_schema_ready() {
  local release_id="$1"
  local frontend_build_id="$2"
  local schema_version="$3"
  local ready
  if [ "$TEST_MODE" = true ]; then
    [ "${MAGICPODCAST_RELEASE_TEST_READY_FAIL:-false}" != true ] || return 1
    return 0
  fi
  local frontend_port backend_port=8080
  if [ -f "$RELEASE_ROOT/rolling-targets.json" ]; then
    read -r frontend_port backend_port <<< "$("$NODE_BIN" "$SCRIPT_DIR/rolling-production.mjs" ports)"
  fi
  ready="$($CURL_BIN --fail --silent --show-error "http://127.0.0.1:$backend_port/ready" 2>/dev/null)" || return 1
  printf '%s\n' "$ready" | grep -Fq '"status":"ok"' || return 1
  printf '%s\n' "$ready" | grep -Fq "\"release_id\":\"$release_id\"" || return 1
  printf '%s\n' "$ready" | grep -Fq "\"frontend_build_id\":\"$frontend_build_id\"" || return 1
  printf '%s\n' "$ready" | grep -Fq "\"schema_version\":$schema_version" || return 1
  printf '%s\n' "$ready" | grep -Fq '"build_mode":"release"' || return 1
  printf '%s\n' "$ready" | grep -Fq '"data_profile":"production"' || return 1
}

build_backend() {
  local stage="$1" release_id="$2" started_seconds

  started_seconds=$SECONDS
  if ! (cd "$BACKEND_DIR" && "$GO_BIN" build -o "$stage/backend.api" ./cmd/api > "$stage/backend-build.log" 2>&1); then
    log ERROR "backend build failed release=$release_id"
    error "后端构建失败；当前运行版本未停止"
    return 1
  fi
  if [ ! -x "$stage/backend.api" ]; then
    log ERROR "backend artifact missing release=$release_id"
    error "后端构建未生成可执行产物；当前运行版本未停止"
    return 1
  fi
  record_timing backend_build "$started_seconds"
}

build_release() {
  local release_id="$1"
  local stage="$RELEASE_ROOT/$release_id"
  local frontend_dist_name=".next-release-$release_id"
  local frontend_dist="$FRONTEND_DIR/$frontend_dist_name"
  local frontend_build_id backend_sha commit schema_version worktree_clean asset_prefix
  local phase_started_seconds backend_job="" backend_ok=true frontend_ok=true
  local frontend_command=(run build)
  if [ -n "${MAGICPODCAST_RELEASE_BACKEND_PORT:-}" ]; then
    # Rolling releases start from a separate application directory. The
    # Turbopack server bundle in Next 16.3 fails to render after this move.
    frontend_command+=(-- --webpack)
  fi

  worktree_clean=false
  if git -C "$PROJECT_DIR" diff --quiet --ignore-submodules -- &&
    git -C "$PROJECT_DIR" diff --cached --quiet --ignore-submodules -- &&
    [ -z "$(git -C "$PROJECT_DIR" status --porcelain=v1 --untracked-files=normal)" ]; then
    worktree_clean=true
  fi

  STAGE="$stage"
  DIAGNOSTIC_PHASE=backend_build
  trap 'if [ "$?" -ne 0 ]; then capture_diagnostic "$DIAGNOSTIC_PHASE" failed; fi' EXIT
  mkdir -p "$stage"
  log INFO "build started release=$release_id"

  if ! cp "$FRONTEND_DIR/tsconfig.json" "$stage/tsconfig.before-build"; then
    log ERROR "frontend tsconfig backup failed release=$release_id"
    error "无法保存前端构建配置；当前运行版本未停止"
    return 1
  fi
  if ! cp "$FRONTEND_DIR/next-env.d.ts" "$stage/next-env.before-build"; then
    log ERROR "frontend next-env backup failed release=$release_id"
    error "无法保存前端类型环境配置；当前运行版本未停止"
    restore_frontend_tsconfig "$stage" || true
    return 1
  fi
  rm -rf "$frontend_dist" || return 1
  # Only seed TypeScript metadata. Bundles and asset prefixes are release-specific.
  local source_id="${MAGICPODCAST_CACHE_SOURCE_ID:-}" type_cache
  if [[ "$source_id" =~ ^[A-Za-z0-9_-]+$ ]]; then
    type_cache="$RELEASE_ROOT/$source_id/frontend.next/cache/.tsbuildinfo"
    if [ -f "$type_cache" ] && [ ! -L "$type_cache" ] &&
      mkdir -p "$frontend_dist/cache" && cp "$type_cache" "$frontend_dist/cache/.tsbuildinfo"; then
      log INFO "typescript cache seeded release=$release_id"
    fi
  fi
  if [ "${MAGICPODCAST_RELEASE_PARALLEL_BUILD:-false}" = true ]; then
    (trap - EXIT; build_backend "$stage" "$release_id") &
    backend_job=$!
  elif ! build_backend "$stage" "$release_id"; then
    return 1
  fi

  DIAGNOSTIC_PHASE=frontend_build
  phase_started_seconds=$SECONDS
  if (cd "$FRONTEND_DIR" && \
    MAGICPODCAST_NEXT_DIST_DIR="$frontend_dist_name" \
    MAGICPODCAST_RELEASE_ID="$release_id" \
    MAGICPODCAST_SERVER_MODE=release \
    NEXT_PUBLIC_IMAGE_OPTIMIZER_PATH="$IMAGE_OPTIMIZER_PATH" \
    "$NPM_BIN" "${frontend_command[@]}" > "$stage/frontend-build.log" 2>&1); then
    record_timing frontend_build "$phase_started_seconds"
  else
    frontend_ok=false
  fi
  if [ -n "$backend_job" ] && ! wait "$backend_job"; then
    backend_ok=false
  fi
  if [ "$frontend_ok" = false ] || [ "$backend_ok" = false ]; then
    if [ "$frontend_ok" = false ]; then
      log ERROR "frontend build failed release=$release_id"
      error "前端构建失败；当前运行版本未停止"
    fi
    if [ "$backend_ok" = false ]; then
      DIAGNOSTIC_PHASE=backend_build
    fi
    restore_frontend_tsconfig "$stage" || true
    rm -rf "$frontend_dist"
    return 1
  fi
  DIAGNOSTIC_PHASE=stage_verification
  phase_started_seconds=$SECONDS
  if ! "$NODE_BIN" "$IMAGE_OPTIMIZER_VERIFIER" "$frontend_dist" "$IMAGE_OPTIMIZER_PATH" >> "$stage/frontend-build.log" 2>&1; then
    log ERROR "frontend image optimizer path verification failed release=$release_id"
    restore_frontend_tsconfig "$stage" || true
    rm -rf "$frontend_dist"
    error "前端图片优化路径校验失败；当前运行版本未停止"
    return 1
  fi
  if [ ! -f "$frontend_dist/BUILD_ID" ]; then
    log ERROR "frontend BUILD_ID missing release=$release_id"
    restore_frontend_tsconfig "$stage" || true
    rm -rf "$frontend_dist"
    error "前端构建未生成 BUILD_ID；当前运行版本未停止"
    return 1
  fi

  frontend_build_id="$(tr -d '\r\n' < "$frontend_dist/BUILD_ID")"
  asset_prefix="/__magicpodcast/releases/$release_id"
  if ! "$NODE_BIN" \
    "$ASSET_PREFIX_VERIFIER" \
    "$frontend_dist" \
    "$asset_prefix" >> "$stage/frontend-build.log" 2>&1; then
    log ERROR "frontend asset prefix verification failed release=$release_id"
    restore_frontend_tsconfig "$stage" || true
    rm -rf "$frontend_dist"
    error "前端静态资源版本校验失败；当前运行版本未停止"
    return 1
  fi
  record_timing frontend_artifact_verification "$phase_started_seconds"
  backend_sha="$(hash_file "$stage/backend.api")"
  commit="$(git -C "$PROJECT_DIR" rev-parse HEAD 2>/dev/null || printf 'nogit')"
  schema_version="$(database_schema_version || printf 'unknown')"
  if ! restore_frontend_tsconfig "$stage"; then
    log ERROR "frontend tsconfig restore failed release=$release_id"
    rm -rf "$frontend_dist"
    error "无法恢复前端构建配置；当前运行版本未停止"
    return 1
  fi
  mv "$frontend_dist" "$stage/frontend.next"
  write_manifest "$stage/manifest.env" "$release_id" "$frontend_build_id" "$backend_sha" "$commit" "$schema_version" "$asset_prefix"
  printf 'worktree_clean=%s\n' "$worktree_clean" >> "$stage/manifest.env"
  if [ -n "${MAGICPODCAST_RELEASE_BACKEND_PORT:-}" ]; then
    printf 'backend_port=%s\n' "$MAGICPODCAST_RELEASE_BACKEND_PORT" >> "$stage/manifest.env"
  fi
  log INFO "build verified release=$release_id frontend_build_id=$frontend_build_id"
  printf '%s\n' "$stage"
}

verify_stage() {
  local stage="$1"
  local release_id frontend_build_id backend_sha
  release_id="$(manifest_value release_id "$stage/manifest.env")"
  frontend_build_id="$(manifest_value frontend_build_id "$stage/manifest.env")"
  backend_sha="$(manifest_value backend_sha256 "$stage/manifest.env")"
  [ -x "$stage/backend.api" ] || return 1
  [ -d "$stage/frontend.next" ] || return 1
  [ -f "$stage/frontend.next/BUILD_ID" ] || return 1
  "$NODE_BIN" "$IMAGE_OPTIMIZER_VERIFIER" "$stage/frontend.next" "$IMAGE_OPTIMIZER_PATH" >/dev/null || return 1
  "$NODE_BIN" \
    "$ASSET_PREFIX_VERIFIER" \
    "$stage/frontend.next" \
    "/__magicpodcast/releases/$(manifest_value release_id "$stage/manifest.env")" \
    >/dev/null || return 1
  [ "$release_id" = "$(basename "$stage")" ] || return 1
  [ "$frontend_build_id" = "$(tr -d '\r\n' < "$stage/frontend.next/BUILD_ID")" ] || return 1
  [ "$backend_sha" = "$(hash_file "$stage/backend.api")" ] || return 1
}

stop_services() {
  log INFO "switch stop requested"
  if ! "$STOP_SCRIPT" >> "$RELEASE_LOG" 2>&1; then
    log ERROR "stop script failed"
    return 1
  fi
  wait_for_ports_gone || {
    log ERROR "ports remained after stop"
    return 1
  }
}

start_services() {
  local release_id="$1"
  local frontend_build_id="$2"
  local asset_prefix
  asset_prefix="$(manifest_value asset_prefix "$CURRENT_FILE")"
  log INFO "start requested release=$release_id"
  if ! MAGICPODCAST_RELEASE_ID="$release_id" \
    MAGICPODCAST_FRONTEND_BUILD_ID="$frontend_build_id" \
    MAGICPODCAST_ASSET_PREFIX="$asset_prefix" \
    "$START_SCRIPT" --prod --no-build >> "$RELEASE_LOG" 2>&1; then
    log ERROR "start failed release=$release_id"
    return 1
  fi
}

PREVIOUS_DIR=""
PREVIOUS_ID=""
PREVIOUS_FRONTEND_ID=""
PREVIOUS_BACKEND_SHA=""
PREVIOUS_SCHEMA_VERSION=""
PREVIOUS_ASSET_PREFIX=""
OLD_BACKEND_MOVED=false
OLD_FRONTEND_MOVED=false
NEW_BACKEND_INSTALLED=false
NEW_FRONTEND_INSTALLED=false
ACTIVE_RELEASE_ID=""
ACTIVE_FRONTEND_ID=""

capture_previous_artifacts() {
  local current_id="$1"
  local frontend_id="$2"
  local backend_sha="$3"
  local schema_version="$4"
  local current_asset_prefix
  current_asset_prefix="$(manifest_value asset_prefix "$CURRENT_FILE")"
  PREVIOUS_ID="$current_id"
  PREVIOUS_FRONTEND_ID="$frontend_id"
  PREVIOUS_BACKEND_SHA="$backend_sha"
  PREVIOUS_SCHEMA_VERSION="$schema_version"
  PREVIOUS_ASSET_PREFIX="$current_asset_prefix"
  PREVIOUS_DIR="$RELEASE_ROOT/${current_id}-previous-$(date -u '+%Y%m%dT%H%M%SZ')-$$"
  mkdir -p "$PREVIOUS_DIR"

  if ! mv "$BACKEND_DIR/api" "$PREVIOUS_DIR/backend.api"; then
    return 1
  fi
  OLD_BACKEND_MOVED=true
  if ! mv "$FRONTEND_DIR/.next" "$PREVIOUS_DIR/frontend.next"; then
    mv "$PREVIOUS_DIR/backend.api" "$BACKEND_DIR/api" || true
    OLD_BACKEND_MOVED=false
    return 1
  fi
  OLD_FRONTEND_MOVED=true
  write_manifest "$PREVIOUS_DIR/manifest.env" "$current_id" "$frontend_id" "$backend_sha" "previous" "$schema_version" "$current_asset_prefix"
  write_pointer "$PREVIOUS_FILE" "$current_id" "$frontend_id" "$backend_sha" "$PREVIOUS_DIR" "$schema_version" "$current_asset_prefix"
}

install_stage() {
  local stage="$1"
  local preserve_stage="${2:-false}"
  if [ "$preserve_stage" = true ]; then
    cp -p "$stage/backend.api" "$BACKEND_DIR/api" || return 1
  elif ! mv "$stage/backend.api" "$BACKEND_DIR/api"; then
    return 1
  fi
  NEW_BACKEND_INSTALLED=true
  if [ "$preserve_stage" = true ]; then
    cp -R "$stage/frontend.next" "$FRONTEND_DIR/.next" || return 1
  elif ! mv "$stage/frontend.next" "$FRONTEND_DIR/.next"; then
    return 1
  fi
  NEW_FRONTEND_INSTALLED=true
}

restore_previous() {
  local failed_dir="$RELEASE_ROOT/${ACTIVE_RELEASE_ID}-failed-$(date -u '+%Y%m%dT%H%M%SZ')-$$"
  mkdir -p "$failed_dir"

  if [ "$NEW_FRONTEND_INSTALLED" = true ] && [ -d "$FRONTEND_DIR/.next" ]; then
    mv "$FRONTEND_DIR/.next" "$failed_dir/frontend.next" || true
  fi
  if [ "$NEW_BACKEND_INSTALLED" = true ] && [ -f "$BACKEND_DIR/api" ]; then
    mv "$BACKEND_DIR/api" "$failed_dir/backend.api" || true
  fi

  if [ "$OLD_BACKEND_MOVED" = true ] && [ ! -f "$BACKEND_DIR/api" ]; then
    mv "$PREVIOUS_DIR/backend.api" "$BACKEND_DIR/api" || return 1
  fi
  if [ "$OLD_FRONTEND_MOVED" = true ] && [ ! -d "$FRONTEND_DIR/.next" ]; then
    mv "$PREVIOUS_DIR/frontend.next" "$FRONTEND_DIR/.next" || return 1
  fi

  write_pointer "$CURRENT_FILE" "$PREVIOUS_ID" "$PREVIOUS_FRONTEND_ID" "$PREVIOUS_BACKEND_SHA" "$PREVIOUS_DIR" "$PREVIOUS_SCHEMA_VERSION" "$PREVIOUS_ASSET_PREFIX"
  log WARN "rollback artifacts restored release=$PREVIOUS_ID failed_dir=$failed_dir"
  if ! start_services "$PREVIOUS_ID" "$PREVIOUS_FRONTEND_ID"; then
    log ERROR "rollback start failed release=$PREVIOUS_ID"
    return 1
  fi
  if ! verify_health "$PREVIOUS_ID" "$PREVIOUS_FRONTEND_ID"; then
    log ERROR "rollback health verification failed release=$PREVIOUS_ID"
    return 1
  fi
  log INFO "rollback completed release=$PREVIOUS_ID"
}

deploy_release() {
  local stage="$1"
  local services_already_stopped="${2:-false}"
  local release_id frontend_id backend_sha schema_version current_id current_frontend_id current_backend_sha current_schema_version
  local asset_prefix

  release_id="$(manifest_value release_id "$stage/manifest.env")"
  frontend_id="$(manifest_value frontend_build_id "$stage/manifest.env")"
  backend_sha="$(manifest_value backend_sha256 "$stage/manifest.env")"
  asset_prefix="$(manifest_value asset_prefix "$stage/manifest.env")"
  schema_version="${MAGICPODCAST_RELEASE_SCHEMA_VERSION_OVERRIDE:-$(manifest_value schema_version "$stage/manifest.env")}"
  [[ "$schema_version" =~ ^[0-9]+$ ]] || return 1
  ACTIVE_RELEASE_ID="$release_id"
  ACTIVE_FRONTEND_ID="$frontend_id"
  DIAGNOSTIC_PHASE=switch

  if [ "$services_already_stopped" = true ]; then
    wait_for_ports_gone || return 1
  else
    verify_current_processes || return 1
  fi
  current_id="$(manifest_value release_id "$CURRENT_FILE")"
  current_frontend_id="$(manifest_value frontend_build_id "$CURRENT_FILE")"
  current_backend_sha="$(manifest_value backend_sha256 "$CURRENT_FILE")"
  if [ -z "$current_id" ]; then
    current_id="legacy-$(hash_file "$BACKEND_DIR/api" | cut -c1-16)"
  fi
  if [ -z "$current_frontend_id" ] && [ -f "$FRONTEND_DIR/.next/BUILD_ID" ]; then
    current_frontend_id="$(tr -d '\r\n' < "$FRONTEND_DIR/.next/BUILD_ID")"
  fi
  if [ -z "$current_backend_sha" ]; then
    current_backend_sha="$(hash_file "$BACKEND_DIR/api")"
  fi
  # The database may already be at the new release's schema while the
  # previous artifact still requires the older schema. Preserve the schema
  # paired with the previous artifact for rollback checks.
  current_schema_version="$(manifest_value schema_version "$CURRENT_FILE")"
  if [ -z "$current_schema_version" ]; then
    current_schema_version="$(database_schema_version || printf 'unknown')"
  fi

  # Preserve both asset sets before moving either release or stopping listeners.
  local public_assets="${MAGICPODCAST_RELEASE_ASSETS_DIR:-}"
  if [ -n "$public_assets" ]; then
    if [[ "$public_assets" != /* ]] || [ "$public_assets" = / ]; then
      error "静态资源存档需要独立的绝对目录"
      return 1
    fi
    if [ -n "$(manifest_value asset_prefix "$CURRENT_FILE")" ]; then
      "$NODE_BIN" "$SCRIPT_DIR/retain-release-assets.mjs" "$public_assets" "$current_id" "$FRONTEND_DIR/.next" || return 1
    fi
    "$NODE_BIN" "$SCRIPT_DIR/retain-release-assets.mjs" "$public_assets" "$release_id" "$stage/frontend.next" || return 1
  fi

  if [ "$services_already_stopped" != true ] && ! stop_services; then
    log WARN "stop incomplete; attempting to keep previous release available"
    capture_diagnostic switch failed
    DIAGNOSTIC_CAPTURED=true
    if start_services "$current_id" "$current_frontend_id" && verify_health "$current_id" "$current_frontend_id"; then
      capture_diagnostic rollback success
    else
      capture_diagnostic rollback failed
    fi
    return 1
  fi
  if ! capture_previous_artifacts "$current_id" "$current_frontend_id" "$current_backend_sha" "$current_schema_version"; then
    error "无法保存上一版本，未切换新版本"
    log ERROR "failed to retain previous artifacts"
    capture_diagnostic switch failed
    DIAGNOSTIC_CAPTURED=true
    if [ "$OLD_BACKEND_MOVED" = true ] && [ ! -f "$BACKEND_DIR/api" ]; then
      mv "$PREVIOUS_DIR/backend.api" "$BACKEND_DIR/api" || true
    fi
    if [ "$OLD_FRONTEND_MOVED" = true ] && [ ! -d "$FRONTEND_DIR/.next" ]; then
      mv "$PREVIOUS_DIR/frontend.next" "$FRONTEND_DIR/.next" || true
    fi
    if [ "$services_already_stopped" != true ]; then
      if start_services "$current_id" "$current_frontend_id" && verify_health "$current_id" "$current_frontend_id"; then
        capture_diagnostic rollback success
      else
        capture_diagnostic rollback failed
      fi
    else
      capture_diagnostic rollback not_attempted
    fi
    return 1
  fi
  DIAGNOSTIC_PHASE=switch
  if ! install_stage "$stage" "$services_already_stopped"; then
    error "新版本切换失败，开始自动回退"
    log ERROR "install failed release=$release_id"
    recover_failed_release
    return 1
  fi

  if [ "$(hash_file "$BACKEND_DIR/api")" != "$backend_sha" ] ||
    [ "$(tr -d '\r\n' < "$FRONTEND_DIR/.next/BUILD_ID")" != "$frontend_id" ]; then
    error "已安装产物与目标 stage 不一致，开始自动回退"
    log ERROR "installed artifact verification failed release=$release_id"
    recover_failed_release
    return 1
  fi

  write_pointer "$CURRENT_FILE" "$release_id" "$frontend_id" "$backend_sha" "$RELEASE_ROOT/$release_id" "$schema_version" "$asset_prefix"
  log INFO "switch installed release=$release_id"
  DIAGNOSTIC_PHASE=start
  if ! start_services "$release_id" "$frontend_id"; then
    log ERROR "post-switch start failed release=$release_id"
    recover_failed_release
    return 1
  fi
  DIAGNOSTIC_PHASE=health
  if ! verify_health "$release_id" "$frontend_id"; then
    log ERROR "post-switch health verification failed release=$release_id"
    recover_failed_release
    return 1
  fi
  log INFO "switch completed release=$release_id"
  info "发布完成: release=$release_id frontend_build_id=$frontend_id"
}

rollback_command() {
  local previous_id previous_frontend_id previous_backend_sha previous_dir previous_schema_version current_schema_version previous_asset_prefix
  previous_id="$(manifest_value release_id "$PREVIOUS_FILE")"
  previous_frontend_id="$(manifest_value frontend_build_id "$PREVIOUS_FILE")"
  previous_backend_sha="$(manifest_value backend_sha256 "$PREVIOUS_FILE")"
  previous_dir="$(manifest_value artifact_dir "$PREVIOUS_FILE")"
  [ -n "$previous_id" ] && [ -n "$previous_dir" ] || {
    error "没有可回退的上一版本"
    return 1
  }
  previous_schema_version="$(manifest_value schema_version "$PREVIOUS_FILE")"
  previous_asset_prefix="$(manifest_value asset_prefix "$PREVIOUS_FILE")"
  if [ -z "$previous_schema_version" ] && [ -f "$previous_dir/manifest.env" ]; then
    previous_schema_version="$(manifest_value schema_version "$previous_dir/manifest.env")"
  fi
  if [ -z "$previous_asset_prefix" ] && [ -f "$previous_dir/manifest.env" ]; then
    previous_asset_prefix="$(manifest_value asset_prefix "$previous_dir/manifest.env")"
  fi
  current_schema_version="$(database_schema_version || printf 'unknown')"
  if ! [[ "$previous_schema_version" =~ ^[0-9]+$ ]] || ! [[ "$current_schema_version" =~ ^[0-9]+$ ]]; then
    error "拒绝回退：上一版本或当前数据库缺少可验证的 schema 版本；请先准备配对数据库备份"
    log ERROR "rollback schema metadata missing previous=$previous_schema_version current=$current_schema_version"
    return 1
  fi
  if [ "$previous_schema_version" != "$current_schema_version" ]; then
    error "拒绝回退：旧版本要求 schema=${previous_schema_version}，但当前数据库是 schema=${current_schema_version}；请先按配对备份流程恢复数据库"
    log ERROR "rollback schema mismatch previous=${previous_schema_version} current=${current_schema_version}"
    return 1
  fi
  [ -f "$previous_dir/backend.api" ] && [ -d "$previous_dir/frontend.next" ] || {
    error "上一版本产物不完整，拒绝回退"
    return 1
  }

  ACTIVE_RELEASE_ID="$(manifest_value release_id "$CURRENT_FILE")"
  ACTIVE_FRONTEND_ID="$(manifest_value frontend_build_id "$CURRENT_FILE")"
  PREVIOUS_ID="$previous_id"
  PREVIOUS_FRONTEND_ID="$previous_frontend_id"
  PREVIOUS_BACKEND_SHA="$previous_backend_sha"
  PREVIOUS_SCHEMA_VERSION="$previous_schema_version"
  PREVIOUS_DIR="$previous_dir"
  OLD_BACKEND_MOVED=true
  OLD_FRONTEND_MOVED=true
  NEW_BACKEND_INSTALLED=true
  NEW_FRONTEND_INSTALLED=true

  verify_current_processes || return 1
  if ! stop_services; then
    return 1
  fi
  if [ -f "$BACKEND_DIR/api" ]; then
    mv "$BACKEND_DIR/api" "$RELEASE_ROOT/${ACTIVE_RELEASE_ID}-rollback-failed-$(date -u '+%Y%m%dT%H%M%SZ')-$$.api" || return 1
  fi
  if [ -d "$FRONTEND_DIR/.next" ]; then
    mv "$FRONTEND_DIR/.next" "$RELEASE_ROOT/${ACTIVE_RELEASE_ID}-rollback-failed-$(date -u '+%Y%m%dT%H%M%SZ')-$$.next" || return 1
  fi
  mv "$previous_dir/backend.api" "$BACKEND_DIR/api" || return 1
  mv "$previous_dir/frontend.next" "$FRONTEND_DIR/.next" || return 1
  write_pointer "$CURRENT_FILE" "$previous_id" "$previous_frontend_id" "$previous_backend_sha" "$previous_dir" "$previous_schema_version" "$previous_asset_prefix"
  if ! start_services "$previous_id" "$previous_frontend_id" || ! verify_health "$previous_id" "$previous_frontend_id"; then
    error "回退后的健康检查失败"
    log ERROR "manual rollback verification failed release=$previous_id"
    return 1
  fi
  log INFO "manual rollback completed release=$previous_id"
  info "回退完成: release=$previous_id frontend_build_id=$previous_frontend_id"
}

MODE="deploy"
DRY_RUN=false
ACTIVATE_STAGE=""
RELEASE_STARTED_SECONDS=$SECONDS
while [ "$#" -gt 0 ]; do
  case "$1" in
    --prod|--production) MODE="deploy" ;;
    --prepare) MODE="prepare" ;;
    --activate-prepared)
      MODE="activate"
      shift
      [ "$#" -gt 0 ] || { usage >&2; exit 2; }
      ACTIVATE_STAGE="$1"
      ;;
    --rollback) MODE="rollback" ;;
    --dry-run) DRY_RUN=true ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
  shift
done

if [ "$DRY_RUN" = true ]; then
  printf 'release_root=%s\n' "$RELEASE_ROOT"
  printf 'project_root=%s\n' "$PROJECT_DIR"
  printf 'current_release=%s\n' "$(manifest_value release_id "$CURRENT_FILE")"
  printf 'previous_release=%s\n' "$(manifest_value release_id "$PREVIOUS_FILE")"
  printf 'no mutation performed\n'
  exit 0
fi

finish_maintenance() {
  local status=$?
  if [ "$status" -ne 0 ] && [ "$DIAGNOSTIC_CAPTURED" != true ]; then
    capture_diagnostic "$DIAGNOSTIC_PHASE" failed
  fi
  if [ "$status" -ne 0 ] && [ "$MODE" = activate ] &&
    [ "$MAGICPODCAST_MAINTENANCE_OWNERSHIP" = owned ] &&
    [ "${maintenance_operation:-}" = recovery ]; then
    stop_services || status=1
    production_maintenance_hold_for_recovery || status=1
  elif ! production_maintenance_finish; then
    status=1
  fi
  exit "$status"
}

trap finish_maintenance EXIT
if [ "$MODE" = deploy ] || [ "$MODE" = rollback ]; then
  production_maintenance_enter "$MODE" || exit 1
elif [ "$MODE" = activate ]; then
  maintenance_operation="${MAGICPODCAST_RELEASE_MAINTENANCE_OPERATION:-deploy}"
  case "$maintenance_operation" in
    migration|recovery) ;;
    *) error "prepared activation requires migration or recovery maintenance"; exit 1 ;;
  esac
  production_maintenance_enter "$maintenance_operation" || exit 1
fi

mkdir -p "$RELEASE_ROOT"
if [ "$MODE" = rollback ]; then
  if [ -f "$RELEASE_ROOT/rolling-targets.json" ]; then
    error "当前使用双版本发布，请用 Production rollback 工作流回退"
    exit 1
  fi
  DIAGNOSTIC_PHASE=rollback
  rollback_command
  exit $?
fi

if [ "$MODE" = activate ]; then
  [[ "${MAGICPODCAST_RELEASE_SCHEMA_VERSION_OVERRIDE:-}" =~ ^[0-9]+$ ]] || {
    error "prepared activation requires the accepted schema version"
    exit 1
  }
  ACTIVATE_STAGE="$(cd "$(dirname "$ACTIVATE_STAGE")" && pwd)/$(basename "$ACTIVATE_STAGE")"
  RELEASE_ROOT="$(cd "$RELEASE_ROOT" && pwd)"
  case "$ACTIVATE_STAGE" in
    "$RELEASE_ROOT"/*) ;;
    *) error "prepared stage must be inside release root"; exit 1 ;;
  esac
  phase_started_seconds=$SECONDS
  if ! verify_stage "$ACTIVATE_STAGE" ||
    [ "$(manifest_value worktree_clean "$ACTIVATE_STAGE/manifest.env")" != true ]; then
    error "prepared release verification failed"
    exit 1
  fi
  record_timing stage_verification "$phase_started_seconds"
  phase_started_seconds=$SECONDS
  if [ -f "$RELEASE_ROOT/rolling-targets.json" ]; then
    "$NODE_BIN" "$SCRIPT_DIR/rolling-production.mjs" maintenance-activate "$ACTIVATE_STAGE" || exit 1
  else
    deploy_release "$ACTIVATE_STAGE" true || exit 1
  fi
  activation_release_id="$(manifest_value release_id "$ACTIVATE_STAGE/manifest.env")"
  activation_frontend_id="$(manifest_value frontend_build_id "$ACTIVATE_STAGE/manifest.env")"
  DIAGNOSTIC_PHASE=readiness
  verify_schema_ready "$activation_release_id" "$activation_frontend_id" "$MAGICPODCAST_RELEASE_SCHEMA_VERSION_OVERRIDE" || {
    error "prepared release readiness verification failed"
    exit 1
  }
  record_timing switch_and_health "$phase_started_seconds"
  record_timing total "$RELEASE_STARTED_SECONDS"
  exit 0
fi

if [ "$MODE" = deploy ] && [ -f "$RELEASE_ROOT/rolling-targets.json" ]; then
  error "当前使用双版本发布，请用 Production deploy 工作流"
  exit 1
fi
if [ "$MODE" = prepare ] && [ -f "$RELEASE_ROOT/rolling-targets.json" ] &&
   [ -z "${MAGICPODCAST_RELEASE_BACKEND_PORT:-}" ]; then
  MAGICPODCAST_RELEASE_BACKEND_PORT="$("$NODE_BIN" "$SCRIPT_DIR/rolling-production.mjs" next-backend-port)"
  export MAGICPODCAST_RELEASE_BACKEND_PORT
  export BACKEND_URL="http://127.0.0.1:$MAGICPODCAST_RELEASE_BACKEND_PORT"
fi

RELEASE_ID="$(date -u '+%Y%m%dT%H%M%SZ')-$(git -C "$PROJECT_DIR" rev-parse --short HEAD 2>/dev/null || printf 'nogit')-$$"
DIAGNOSTIC_PHASE=backend_build
STAGE="$(build_release "$RELEASE_ID")" || { DIAGNOSTIC_CAPTURED=true; exit 1; }
DIAGNOSTIC_PHASE=stage_verification
phase_started_seconds=$SECONDS
if ! verify_stage "$STAGE"; then
  log ERROR "staged release verification failed release=$RELEASE_ID"
  error "新版本最低验证失败；当前运行版本未停止"
  exit 1
fi
record_timing stage_verification "$phase_started_seconds"

if [ "$MODE" = prepare ]; then
  record_timing total "$RELEASE_STARTED_SECONDS"
  info "构建验证完成，未切换: release=$RELEASE_ID"
  printf 'prepared_stage=%s\n' "$STAGE"
  exit 0
fi

phase_started_seconds=$SECONDS
deploy_release "$STAGE"
record_timing switch_and_health "$phase_started_seconds"
record_timing total "$RELEASE_STARTED_SECONDS"
