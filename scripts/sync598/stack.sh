#!/usr/bin/env bash
# sync598 隔离验证栈：受控 RSS 源 + 后端 + 前端，全部只绑 127.0.0.1，
# 数据库、端口、日志与生产完全隔离。绝不触碰生产 DB 或生产服务。
#
# 用法：
#   scripts/sync598/stack.sh up   --home <dir> --worktree <dir> \
#     [--scenario <rss-scenario.json>] [--db <fixture.sqlite>] \
#     [--rss-port 18730] [--back-port 18190] [--front-port 13190]
#   scripts/sync598/stack.sh down --home <dir>
#   scripts/sync598/stack.sh status --home <dir>
#
# 说明：
# - 后端配置镜像生产形态（sync 开启、并发 5、请求间隔 2000ms、连接池
#   10/100、600s 读写超时、SQL debug 日志），但外部集成全部惰性化：
#   xyz_api 指向 127.0.0.1:9，podcast_index/email/llm 关闭。
# - 定时调度器关闭（MAGICPODCAST_DISABLE_SCHEDULER=1），同步只由驱动器
#   显式触发；.env 不加载（MAGICPODCAST_SKIP_DOTENV=1）。

set -euo pipefail

PORTS_RSS_DEFAULT=18730
PORTS_BACK_DEFAULT=18190
PORTS_FRONT_DEFAULT=13190

usage() { grep '^#' "$0" | head -30; exit 1; }

wait_http() {
  local url="$1" label="$2" tries="${3:-60}"
  for _ in $(seq 1 "$tries"); do
    if curl -sfL -o /dev/null "$url"; then return 0; fi
    sleep 1
  done
  echo "stack: $label failed to become ready at $url" >&2
  return 1
}

write_config() {
  cat > "$home/config.yaml" <<EOF
# sync598 隔离验证配置：镜像生产形态，外部集成惰性化。
server:
  host: "127.0.0.1"
  port: BACK_PORT_PLACEHOLDER
  mode: debug
  read_timeout: 600
  write_timeout: 600
  cors:
    enabled: true
    allow_origins:
      - "http://127.0.0.1:$front_port"
      - "http://localhost:$front_port"
    allow_methods: [GET, POST, PUT, DELETE, OPTIONS]
    allow_headers: [Origin, Content-Type, Authorization, Accept, X-Requested-With]
    expose_headers: [Content-Length]
    allow_credentials: true
    max_age: 86400

database:
  path: "DB_PATH_PLACEHOLDER"
  debug: true
  max_idle_conns: 10
  max_open_conns: 100
  conn_max_lifetime: 3600

xyz_api:
  url: "http://127.0.0.1:9"
  timeout: 30
  max_retries: 3
  retry_interval: 1000

sync:
  enabled: true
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
EOF
  sed -i '' "s/BACK_PORT_PLACEHOLDER/${back_port}/; s|DB_PATH_PLACEHOLDER|${db_path}|g" "$home/config.yaml"
}


port_free() {
  ! lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1
}

cmd="${1:-}"; shift || true
case "$cmd" in
  up)
    home=""; worktree=""; scenario=""; db=""; rss_state=""; rss_mirror=""; api_bin=""; rss_port=$PORTS_RSS_DEFAULT; back_port=$PORTS_BACK_DEFAULT; front_port=$PORTS_FRONT_DEFAULT
    while [ $# -gt 0 ]; do
      case "$1" in
        --home) home="$2"; shift 2;;
        --worktree) worktree="$2"; shift 2;;
        --scenario) scenario="$2"; shift 2;;
        --db) db="$2"; shift 2;;
        --rss-state) rss_state="$2"; shift 2;;
        --rss-mirror) rss_mirror="$2"; shift 2;;
        --api-bin) api_bin="$2"; shift 2;;
        --rss-port) rss_port="$2"; shift 2;;
        --back-port) back_port="$2"; shift 2;;
        --front-port) front_port="$2"; shift 2;;
        *) usage;;
      esac
    done
    [ -n "$home" ] && [ -n "$worktree" ] || usage
    [ -n "$db" ] || { echo "stack: --db is required (fixture copy; never the production db)" >&2; exit 1; }
    [ -f "$db" ] || { echo "stack: fixture db not found: $db" >&2; exit 1; }
    for port in "$rss_port" "$back_port" "$front_port"; do
      port_free "$port" || { echo "stack: port $port busy" >&2; exit 1; }
    done

    mkdir -p "$home/bin" "$home/logs" "$home/pids" "$home/rss-state"
    if [ -n "$rss_state" ]; then rss_state_dir="$rss_state"; else rss_state_dir="$home/rss-state"; fi
    mkdir -p "$rss_state_dir"
    db_abs="$(cd "$(dirname "$db")" && pwd)/$(basename "$db")"
    chmod 644 "$db_abs"
    db_path="$db_abs"
    write_config

    # 1) 受控 RSS 源
    if [ -n "$scenario" ]; then
      node "$worktree/scripts/sync598/rss-server.mjs" \
        --scenario "$scenario" --state "$rss_state_dir" --port "$rss_port" \
        ${rss_mirror:+--mirror "$rss_mirror"} \
        </dev/null >"$home/logs/rss.log" 2>&1 &
      echo $! > "$home/pids/rss.pid"
      disown $! 2>/dev/null || true
      wait_http "http://127.0.0.1:$rss_port/admin/state" "rss"
    fi

    # 2) 后端（可注入预编译二进制：修复前/后对照用）
    if [ -n "$api_bin" ]; then
      cp "$api_bin" "$home/bin/api"
      chmod 755 "$home/bin/api"
    else
      ( cd "$worktree/backend" && go build -o "$home/bin/api" ./cmd/api ) >/dev/null
    fi
    CONFIG_PATH="$home/config.yaml" \
    MAGICPODCAST_SKIP_DOTENV=1 \
    MAGICPODCAST_DISABLE_SCHEDULER=1 \
    MAGICPODCAST_SERVER_HOST=127.0.0.1 \
    MAGICPODCAST_SERVER_PORT="$back_port" \
    MAGICPODCAST_DATABASE_PATH="$db_abs" \
    MAGICPODCAST_DATABASE_DEBUG=false \
      "$home/bin/api" </dev/null >"$home/logs/backend.log" 2>&1 &
    echo $! > "$home/pids/backend.pid"
    disown $! 2>/dev/null || true
    wait_http "http://127.0.0.1:$back_port/ready" "backend" 120

    # 3) 前端（生产构建 + next start，经 rewrites 回源后端）
    ( cd "$worktree/frontend" && \
      BACKEND_URL="http://127.0.0.1:$back_port" \
      PORT="$front_port" \
      NEXT_TELEMETRY_DISABLED=1 \
      nohup ./node_modules/.bin/next start -H 127.0.0.1 -p "$front_port" \
        </dev/null >"$home/logs/frontend.log" 2>&1 & echo $! > "$home/pids/frontend.pid"; disown $! 2>/dev/null || true )
    sleep 2
    # 前端 "/" 会 307 到 /discovery；跟随重定向确认页面可用即可。
    code="000"
    for _ in $(seq 1 60); do
      code=$(curl -sL -m 5 -o /dev/null -w "%{http_code}" "http://127.0.0.1:$front_port/" || echo 000)
      [ "$code" = "200" ] && break
      sleep 1
    done
    [ "$code" = "200" ] || { echo "stack: frontend failed to become ready at http://127.0.0.1:$front_port" >&2; exit 1; }

    echo "stack: rss=$( [ -n "$scenario" ] && echo "http://127.0.0.1:$rss_port" || echo off ) backend=http://127.0.0.1:$back_port frontend=http://127.0.0.1:$front_port"
    exit 0
    ;;

  down)
    home=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --home) home="$2"; shift 2;;
        *) usage;;
      esac
    done
    [ -n "$home" ] || usage
    for name in frontend backend rss; do
      pidfile="$home/pids/$name.pid"
      if [ -f "$pidfile" ]; then
        pid="$(cat "$pidfile")"
        # next start 是 shell 包装，需连带子进程
        pkill -P "$pid" 2>/dev/null || true
        kill "$pid" 2>/dev/null || true
        rm -f "$pidfile"
      fi
    done
    sleep 1
    echo "stack: stopped"
    ;;

  status)
    home=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --home) home="$2"; shift 2;;
        *) usage;;
      esac
    done
    [ -n "$home" ] || usage
    for probe in "backend.log" "frontend.log" "rss.log"; do
      if [ -f "$home/logs/$probe" ]; then
        echo "== $probe (last 5) =="; tail -5 "$home/logs/$probe"
      fi
    done
    for pidfile in "$home"/pids/*.pid; do
      [ -f "$pidfile" ] || continue
      pid="$(cat "$pidfile")"
      if kill -0 "$pid" 2>/dev/null; then echo "RUNNING $(basename "$pidfile" .pid) pid=$pid"; else echo "DEAD $(basename "$pidfile" .pid) pid=$pid"; fi
    done
    ;;

  *) usage;;
esac
