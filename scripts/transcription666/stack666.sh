#!/usr/bin/env bash
# 转写健壮性专项（#666-#677）隔离栈。
#
# 端口：后端 18200 / 前端 13200 / 音频源 18740，全部只绑 127.0.0.1；
# 独立 DB（fixture 拷贝，绝不接生产库）；飞书操作经 lark-stub.mjs 全部留痕，
# 真实远端写入为零（stub 为本地进程，按构造不外联）。
#
# 用法：
#   stack666.sh cast-db --home <home> --worktree <worktree>     # 铸造空库 fixture
#   stack666.sh up --home <home> --worktree <worktree> --db <fixture>
#               [--api-bin <预编译后端>] [--schedule-cron <cron>] [--back-port N]
#               [--scenario <场景 JSON，传给 lark-stub>]
#   stack666.sh down --home <home>
set -euo pipefail

BACK_PORT_DEFAULT=18200
FRONT_PORT_DEFAULT=13200
AUDIO_PORT_DEFAULT=18740

usage() { grep '^#   ' "$0" | head -8; exit 1; }
port_free() { ! lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1; }
wait_http() {
  local url="$1" name="$2" tries="${3:-60}"
  for _ in $(seq 1 "$tries"); do
    if curl -fsS -o /dev/null "$url" 2>/dev/null; then return 0; fi
    sleep 1
  done
  echo "stack666: $name 未就绪：$url" >&2
  return 1
}

    # 清除继承的 MAGICPODCAST_*（本机生产栈会导出一批），只保留 backend.env 显式
    # 声明的覆盖——否则隔离后端会把音频/成果写进生产存储目录。
    clear_inherited_magicpodcast_env() {
      local name
      while IFS= read -r name; do
        [ -n "$name" ] && unset "$name"
      done < <(env | sed -n 's/^\(MAGICPODCAST_[A-Za-z0-9_]*\)=.*/\1/p')
    }


write_config() { # $1=home $2=back_port $3=db $4=worktree $5=cron
  # 回退演练（#676）：ROLLBACK_MODE=1 关闭来源兼容/自动恢复/时长分级/解析兼容。
  if [ "${ROLLBACK_MODE:-0}" = "1" ]; then
    RC_COMPAT=false; RC_RECOVERY=false; RC_DURATION="off"; RC_PARSE=false
  else
    RC_COMPAT=true; RC_RECOVERY=true; RC_DURATION="block"; RC_PARSE=true
  fi
  local home="$1" back_port="$2" db="$3" worktree="$4" cron="$5"
  cat > "$home/config.yaml" <<EOF
# transcription666 隔离验证配置：镜像生产形态；外部音频源指向 audio-server，
# 飞书操作指向 lark-stub，全部留痕、零真实远端写入。
server:
  host: "127.0.0.1"
  port: $back_port
  mode: debug
  read_timeout: 600
  write_timeout: 600
  cors:
    enabled: true
    allow_origins:
      - "http://127.0.0.1:$FRONT_PORT_DEFAULT"
      - "http://localhost:$FRONT_PORT_DEFAULT"
    allow_methods: [GET, POST, PUT, DELETE, OPTIONS]
    allow_headers: [Origin, Content-Type, Authorization, Accept, X-Requested-With]
    expose_headers: [Content-Length]
    allow_credentials: true
    max_age: 86400

database:
  path: "$db"
  debug: false
  max_idle_conns: 1
  max_open_conns: 1
  busy_timeout_ms: 5000
  conn_max_lifetime: 3600

discovery:
  timezone: "Asia/Shanghai"

xyz_api:
  url: "http://127.0.0.1:9"
  timeout: 30
  max_retries: 3
  retry_interval: 1000

sync:
  enabled: false
  schedule: "0 2 * * *"
  concurrency: 5
  request_interval: 2000
  max_podcasts: 0

podcast_index:
  path: ""

logging:
  level: info
  format: text
  output: ""
  rotate: false

search:
  weights:
    podcast_title: 1.0
    episode_title: 1.0
    author: 0.8
    podcast_desc: 0.7
    episode_content: 0.7
  match_multipliers:
    exact: 1.5
    prefix: 1.2
    contains: 1.0
    occurrence: 0.1
  default_page_size: 20
  max_page_size: 100

user:
  phone: ""

email:
  enabled: false

llm:
  enabled: false

processing:
  enabled: true
  pipeline_version: "focus-processing-v2"
  audio_source_compat: ${RC_COMPAT}
  audio_auto_recovery: ${RC_RECOVERY}
  audio_duration_check_mode: "${RC_DURATION}"
  transcript_parse_compat: ${RC_PARSE}
  audio_root: "$home/audio"
  artifact_root: "$home/artifacts"
  lark_cli: "$worktree/scripts/transcription666/lark-stub.mjs"
  lark_work_root: "$home/lark"
  worker_scan_interval: "1s"
  external_poll_interval: "2s"
  worker_batch_size: 8
  runtime:
    python: "/usr/bin/python3"
    host_script: "$worktree/backend/internal/codexruntime/runtime_host.py"
    work_root: "$home/runtime"
    https_proxy: ""
  schedule:
    enabled: true
    cron: "$cron"
    timezone: "Asia/Shanghai"
    batch_size: 1

feed:
  user_agent: "MagicPodcast/transcription666-isolation"
EOF
}

cmd="${1:-}"; shift || true
case "$cmd" in
  cast-db)
    home=""; worktree=""
    while [ $# -gt 0 ]; do case "$1" in
      --home) home="$2"; shift 2;; --worktree) worktree="$2"; shift 2;; *) usage;; esac; done
    [ -n "$home" ] && [ -n "$worktree" ] || usage
    mkdir -p "$home/dbs"
    fixture="$home/dbs/empty.sqlite"
    rm -f "$fixture"
    # 经仓库自带 data-profile CLI 铸造空库（走后端自己的迁移，版本与代码一致）。
    ( cd "$worktree/backend" && go build -o "$home/dbs/data-profile-cli" ./cmd/data-profile )
    stamp="$home/dbs/.cast-stamp"; touch "$stamp"; sleep 1
    # 迁移内容变化时同名（同小时+schema）夹具会被工具复用导致旧库——先清缓存。
    rm -rf "$home/data-profile-home/fixtures"
    "$home/dbs/data-profile-cli" --project-dir "$worktree" --home "$home/data-profile-home" use fixture empty >/dev/null
    # data-profile 在受管 home 下维护库；取铸造时间之后最新的 sqlite。
    casted="$( { ls -t "$home/data-profile-home"/fixtures/*/magicpodcast.db 2>/dev/null || true; } | head -1 )"
    [ -n "$casted" ] || { echo "stack666: 未找到铸出的空库" >&2; ls -R "$home/data-profile-home" | head -20 >&2; exit 1; }
    cp "$casted" "$fixture"
    chmod 644 "$fixture"
    echo "$fixture"
    ;;
  up)
    home=""; worktree=""; db=""; api_bin=""; cron="0 0 3 * * *"; back_port=$BACK_PORT_DEFAULT; scenario=""
    while [ $# -gt 0 ]; do case "$1" in
      --home) home="$2"; shift 2;;
      --worktree) worktree="$2"; shift 2;;
      --db) db="$2"; shift 2;;
      --api-bin) api_bin="$2"; shift 2;;
      --schedule-cron) cron="$2"; shift 2;;
      --back-port) back_port="$2"; shift 2;;
      --scenario) scenario="$2"; shift 2;;
      *) usage;; esac; done
    [ -n "$home" ] && [ -n "$worktree" ] && [ -n "$db" ] || usage
    [ -f "$db" ] || { echo "stack666: fixture 库不存在：$db" >&2; exit 1; }
    for port in "$back_port" "$FRONT_PORT_DEFAULT" "$AUDIO_PORT_DEFAULT"; do
      port_free "$port" || { echo "stack666: 端口 $port 被占用" >&2; exit 1; }
    done
    mkdir -p "$home/bin" "$home/logs" "$home/pids" "$home/audio" "$home/artifacts" "$home/lark" "$home/runtime"

    db_abs="$(cd "$(dirname "$db")" && pwd)/$(basename "$db")"
    chmod 644 "$db_abs"
    write_config "$home" "$back_port" "$db_abs" "$worktree" "$cron"

    # 1) 模拟音频源（计数每次下载请求）
    node "$worktree/scripts/transcription666/audio-server.mjs" \
      "$home/fixtures" "$AUDIO_PORT_DEFAULT" "$home/logs/audio-server.jsonl" \
      </dev/null >"$home/logs/audio-server.log" 2>&1 &
    echo $! > "$home/pids/audio-server.pid"; disown $! 2>/dev/null || true
    wait_http "http://127.0.0.1:$AUDIO_PORT_DEFAULT/admin/stats" "audio-server"

    # 2) lark-stub 环境准备（场景文件就位；进程按需由后端 exec）
    chmod 755 "$worktree/scripts/transcription666/lark-stub.mjs"
    mkdir -p "$home/lark-stub-home"
    if [ -n "$scenario" ]; then cp "$scenario" "$home/lark-stub-home/scenario.json"; fi

    # 3) 后端（可注入预编译二进制做修复前后对照）
    if [ -n "$api_bin" ]; then
      cp "$api_bin" "$home/bin/api"; chmod 755 "$home/bin/api"
    else
      ( cd "$worktree/backend" && go build -o "$home/bin/api" ./cmd/api ) >/dev/null
    fi
    cat > "$home/backend.env" <<EOF
CONFIG_PATH="$home/config.yaml"
MAGICPODCAST_SKIP_DOTENV=1
MAGICPODCAST_SERVER_HOST=127.0.0.1
MAGICPODCAST_SERVER_PORT="$back_port"
MAGICPODCAST_DATABASE_PATH="$db_abs"
MAGICPODCAST_DATABASE_DEBUG=false
MAGICPODCAST_PROCESSING_LARK_CLI="$worktree/scripts/transcription666/lark-stub.mjs"
MAGICPODCAST_PROCESSING_LARK_WORK_ROOT="$home/lark"
MAGICPODCAST_AUDIO_ISOLATION="resolve=audio666.local=93.184.216.34;dial=127.0.0.1:$AUDIO_PORT_DEFAULT"
MAGICPODCAST_RUNTIME_STUB=1
LARK_STUB_HOME="$home/lark-stub-home"
LARK_STUB_LOG="$home/logs/lark-stub.jsonl"
LARK_STUB_TRANSCRIPT_FILE="$home/lark-stub-home/transcript.txt"
EOF
    start_backend() {
      (
        clear_inherited_magicpodcast_env
        set -a; . "$home/backend.env"; set +a
        exec "$home/bin/api" </dev/null
      ) >>"$home/logs/backend.log" 2>&1 &
      echo $! > "$home/pids/backend.pid"; disown $! 2>/dev/null || true
    }
    start_backend
    wait_http "http://127.0.0.1:$back_port/ready" "backend" 120

    # 4) 前端（.next 已按 BACKEND_URL=18200 预构建；仅页面验收取证用）
    ( cd "$worktree/frontend" && \
      BACKEND_URL="http://127.0.0.1:$back_port" PORT="$FRONT_PORT_DEFAULT" \
      NEXT_TELEMETRY_DISABLED=1 \
      nohup ./node_modules/.bin/next start -H 127.0.0.1 -p "$FRONT_PORT_DEFAULT" \
        </dev/null >"$home/logs/frontend.log" 2>&1 & echo $! > "$home/pids/frontend.pid"; disown $! 2>/dev/null || true )
    sleep 2
    echo "stack666: 栈已启动（backend=$back_port front=$FRONT_PORT_DEFAULT audio=${AUDIO_PORT_DEFAULT}）"
    ;;
  reset-db)
    # 形式: reset-db <home> <fixture>；或 reset-db --home <home> --db <fixture>
    if [ "${1:-}" = "--home" ]; then
      home="${2:-}"; db="${4:-}"
    else
      home="${1:-}"; db="${2:-}"
    fi
    [ -n "$home" ] && [ -n "$db" ] || usage
    if [ -f "$home/pids/backend.pid" ]; then
      kill "$(cat "$home/pids/backend.pid")" 2>/dev/null || true
      sleep 1
      rm -f "$home/pids/backend.pid"
    fi
    # 必须连 -wal/-shm 一起清：残留 WAL 会在新库打开时被重放， resurrect 旧数据。
    rm -f "$db" "$db-wal" "$db-shm"
    cp "$home/dbs/empty.sqlite" "$db"
    chmod 644 "$db"
    # 成果/托管音频/飞书工作目录一并清空：旧 run-N 目录会让新库的发布撞上
    # immutable artifact 已存在（DB 已重置但磁盘残留）。
    rm -rf "$home/artifacts" "$home/audio" "$home/lark"
    mkdir -p "$home/artifacts" "$home/audio" "$home/lark"
    (
      clear_inherited_magicpodcast_env
      set -a; . "$home/backend.env"; set +a
      exec "$home/bin/api" </dev/null
    ) >>"$home/logs/backend.log" 2>&1 &
    echo $! > "$home/pids/backend.pid"; disown $! 2>/dev/null || true
    back_port="$(sed -n 's/^MAGICPODCAST_SERVER_PORT="\([0-9]*\)"/\1/p' "$home/backend.env")"
    wait_http "http://127.0.0.1:$back_port/ready" "backend-reset" 120
    echo "stack666: 库已重置并重启"
    ;;
  restart-backend)
    home="${2:-${1:-}}"
    [ -n "$home" ] || usage
    if [ -f "$home/pids/backend.pid" ]; then
      kill "$(cat "$home/pids/backend.pid")" 2>/dev/null || true
      sleep 1
      rm -f "$home/pids/backend.pid"
    fi
    (
      clear_inherited_magicpodcast_env
      set -a; . "$home/backend.env"; set +a
      exec "$home/bin/api" </dev/null
    ) >>"$home/logs/backend.log" 2>&1 &
    echo $! > "$home/pids/backend.pid"; disown $! 2>/dev/null || true
    back_port="$(sed -n 's/^MAGICPODCAST_SERVER_PORT="\([0-9]*\)"/\1/p' "$home/backend.env")"
    wait_http "http://127.0.0.1:$back_port/ready" "backend-restart" 120
    echo "stack666: 后端已重启"
    ;;
  down)
    home="${2:-${1:-}}"
    [ -n "$home" ] || usage
    for name in backend frontend audio-server; do
      pidfile="$home/pids/$name.pid"
      if [ -f "$pidfile" ]; then
        kill "$(cat "$pidfile")" 2>/dev/null || true
        rm -f "$pidfile"
      fi
    done
    echo "stack666: 栈已停止"
    ;;
  *) usage;;
esac
