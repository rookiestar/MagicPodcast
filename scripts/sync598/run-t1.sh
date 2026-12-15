#!/usr/bin/env bash
# sync598 T1 演练编排：在隔离栈上复现旧版现象并采样。
# 仅使用隔离 DB / 受控 RSS / 回环端口；不触碰生产。
#
# 用法：
#   run-t1.sh counting   # AC2 计数对账样本（8,541 = 7,941 + 600）
#   run-t1.sh import     # AC1 导入重放（33 档 32+1、受限源重试、零单集证据）
#   run-t1.sh interrupt  # AC1 首批导入中断 + 重启续跑
#   run-t1.sh backfill   # AC1 集中补录（同步已关注节目），同期浏览采样
#   run-t1.sh daily      # 日常增量轮
#   run-t1.sh verify     # 导入库的逐档核对
#   run-t1.sh load-idle|load-daily|load-history|load-after   # AC3/AC4 负载基线
#
# 环境变量：
#   SYNC598_HOME   私有产物目录（默认 /Users/rookiestar/.local/share/magicpodcast/sync-598）
#   SYNC598_WT     worktree 路径

set -euo pipefail

HOME_DIR="${SYNC598_HOME:-/Users/rookiestar/.local/share/magicpodcast/sync-598}"
WT="${SYNC598_WT:-/Users/rookiestar/.codex/worktrees/sync-598-baseline/MagicPodcast}"
S="$WT/scripts/sync598"
STACK="$HOME_DIR/stack"
DBS="$HOME_DIR/dbs"
SCEN="$HOME_DIR/scenarios"
R="$HOME_DIR/results"
mkdir -p "$R" "$SCEN"

BACK="http://127.0.0.1:18190"
FRONT="http://127.0.0.1:13190"
RSS="http://127.0.0.1:18730"

# 浏览器探针依赖（playwright-core + 缓存的 headless shell）
export NODE_PATH="${NODE_PATH:-/tmp/persona-580-harness/node_modules}"
export PERSONA_CHROMIUM="${PERSONA_CHROMIUM:-$HOME/Library/Caches/ms-playwright/chromium_headless_shell-1255/chrome-headless-shell-mac-arm64/chrome-headless-shell}"

stack_boot() { # $1=db $2=scenario $3=rss-state(可选) $4=rss-mirror(可选)
  "$S/stack.sh" down --home "$STACK" >/dev/null 2>&1 || true
  sleep 1
  # 清理可能残留的监听（仅限本栈端口）
  for port in 18190 13190 18730; do
    pid=$(lsof -ti ":$port" -sTCP:LISTEN 2>/dev/null | head -1 || true)
    [ -n "$pid" ] && kill "$pid" 2>/dev/null || true
  done
  sleep 1
  # 输出重定向到文件：避免后台常驻子进程继承管道导致外层 tail 永不 EOF。
  "$S/stack.sh" up --home "$STACK" --worktree "$WT" --db "$1" --scenario "$2" \
    ${3:+--rss-state "$3"} ${4:+--rss-mirror "$4"} </dev/null >"$STACK/boot.log" 2>&1
  tail -2 "$STACK/boot.log"
}

stack_down() {
  # 先停栈再动 DB 文件：旧后端进程持有 WAL 文件时覆盖主文件会踩坏镜像。
  "$S/stack.sh" down --home "$STACK" >/dev/null 2>&1 || true
  for port in 18190 13190 18730; do
    pid=$(lsof -ti ":$port" -sTCP:LISTEN 2>/dev/null | head -1 || true)
    [ -n "$pid" ] && kill "$pid" 2>/dev/null || true
  done
  sleep 2
}

fresh_db() { # $1=目标库
  stack_down
  cp "$DBS/schema-template.sqlite" "$1"
  rm -f "$1-wal" "$1-shm"
}

run_driver() { node "$S/import-driver.mjs" "$@"; }

phase="${1:-}"
case "$phase" in
  counting)
    fresh_db "$DBS/counting.sqlite"
    stack_boot "$DBS/counting.sqlite" "$SCEN/counting.json" "$R/counting/rss-state"
    SYNC598_DB="$DBS/counting.sqlite" node "$S/counting-driver.mjs" \
      --scenario "$SCEN/counting.json" --work-dir "$R/counting" --out "$R/counting/result.json"
    ;;

  import)
    fresh_db "$DBS/import33.sqlite"
    stack_boot "$DBS/import33.sqlite" "$SCEN/import33.json" "$R/import33/rss-state"
    run_driver --phase import --scenario "$SCEN/import33.json" \
      --work-dir "$R/import33" --out "$R/import33/import.json" --back-url "$BACK" --rss "$RSS"
    ;;

  interrupt)
    # 中断演练用独立库：全新 32 档导入中途杀后端，验证已提交节目保留。
    fresh_db "$DBS/import33-int.sqlite"
    stack_boot "$DBS/import33-int.sqlite" "$SCEN/import33.json" "$R/import33/rss-state"
    run_driver --phase interrupt --scenario "$SCEN/import33.json" \
      --work-dir "$R/import33" --out "$R/import33/interrupt.json" \
      --back-url "$BACK" --rss "$RSS" \
      --backend-pidfile "$STACK/pids/backend.pid" --interrupt-after-s 8
    echo "run-t1: backend killed; restarting stack (same DB, RSS state kept)"
    stack_boot "$DBS/import33-int.sqlite" "$SCEN/import33.json" "$R/import33/rss-state"
    ;;

  resume)
    # 中断任务的 ID：优先取中断前记录，取不到就用重启后的 latest（即被中断任务）。
    task_id="$(node -e 'const r=require(process.argv[1]);console.log(r.latestTaskBefore?.id ?? r.import32?.taskId ?? "")' "$R/import33/interrupt.json")"
    if [ -z "$task_id" ]; then
      task_id="$(curl -sf -m 15 "$BACK/api/v1/sync/import/tasks/latest" | node -e 'let d="";process.stdin.on("data",(c)=>d+=c).on("end",()=>{const j=JSON.parse(d);const t=j.task??j.data?.task??j.data;console.log(t?.id??"")})')"
    fi
    [ -n "$task_id" ] || { echo "run-t1: cannot resolve interrupted task id" >&2; exit 1; }
    echo "run-t1: resuming task $task_id"
    run_driver --phase resume --task-id "$task_id" --scenario "$SCEN/import33.json" \
      --work-dir "$R/import33" --out "$R/import33/resume.json" --back-url "$BACK" --rss "$RSS"
    ;;

  backfill)
    # 集中补录 + 同期浏览采样与吞吐观察（history 负载档）
    # 显式切换到主导入库（前面阶段可能停在别的演练库上）。
    stack_boot "$DBS/import33.sqlite" "$SCEN/import33.json" "$R/import33/rss-state"
    node "$S/throughput-watch.mjs" --db "$DBS/import33.sqlite" --api-url "$BACK" \
      --rss-log "$R/import33/rss-state/rss-requests.jsonl" --duration-s 900 \
      --interval-ms 2000 --out "$R/import33/throughput-history.jsonl" \
      >"$R/import33/throughput-history.done" 2>&1 &
    WATCH_PID=$!
    node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "history-import33" \
      --runs 20 --targets podcasts,podcast-detail \
      --out "$R/import33/browse-history.json" \
      >"$R/import33/browse-history.log" 2>&1 &
    BROWSE_PID=$!
    run_driver --phase backfill --scenario "$SCEN/import33.json" \
      --work-dir "$R/import33" --out "$R/import33/backfill.json" --back-url "$BACK" --rss "$RSS"
    wait "$BROWSE_PID" || true
    kill "$WATCH_PID" 2>/dev/null || true
    ;;

  daily)
    run_driver --phase daily --scenario "$SCEN/import33.json" \
      --work-dir "$R/import33" --out "$R/import33/daily.json" --back-url "$BACK" --rss "$RSS"
    ;;

  verify)
    run_driver --phase verify --scenario "$SCEN/import33.json" \
      --work-dir "$R/import33" --out "$R/import33/verify.json" --back-url "$BACK" --rss "$RSS"
    ;;

  fault-drill)
    # 「中途断流」样本：先推进断流样刊代次（换 ETag 强制全量抓取），
    # 挂一次性中途断流 → 抓取器重试 → 恢复完整文档 → 数据完整入库。
    # 再演示持续性故障（403）下的失败保留与解除后追平。
    stack_boot "$DBS/import33.sqlite" "$SCEN/import33.json" "$R/import33/rss-state"
    curl -sf -m 10 -X POST "$RSS/admin/advance" \
      -d '{"slug":"dropper-01","add":1}' >/dev/null
    curl -sf -m 10 -X POST "$RSS/admin/fault" \
      -d '{"slug":"dropper-01","fault":"mid-stream-drop"}' >/dev/null
    "$S/sync-all.sh" "$BACK" "$R/import33/fault-sync.json" || true
    curl -sf -m 10 -X POST "$RSS/admin/fault" \
      -d '{"slug":"dropper-01","fault":"restricted"}' >/dev/null
    curl -sf -m 10 -X POST "$RSS/admin/advance" \
      -d '{"slug":"dropper-01","add":1}' >/dev/null
    "$S/sync-all.sh" "$BACK" "$R/import33/fault-restricted.json" || true
    curl -sf -m 10 -X POST "$RSS/admin/fault" -d '{"slug":"dropper-01","fault":null}' >/dev/null
    sleep 40
    "$S/sync-all.sh" "$BACK" "$R/import33/fault-recovery.json" || true
    node -e '
      const fs = require("node:fs");
      const read = (p) => JSON.parse(fs.readFileSync(p, "utf8"));
      fs.writeFileSync(process.argv[3], JSON.stringify({
        dropRound: read(process.argv[1]),
        restrictedRound: read(process.argv[2] + ".restricted"),
        recoveryRound: read(process.argv[2]),
        at: new Date().toISOString(),
      }, null, 2));
      console.error("fault-drill: recorded");
    ' "$R/import33/fault-sync.json" "$R/import33/fault-recovery.json" "$R/import33/fault-drill.json"
    ;;

  load-full)
    # 官方负载序列：一次启动内跑完 空闲→预热→日常→历史→结束后，
    # 保持进程内游标/ETag 状态（与 12-14 事件的长驻进程形态一致）。
    stack_boot "$DBS/load.sqlite" "$SCEN/load-lib.json" "$R/load/rss-state" "$DBS/load.sqlite.episodes.json"
    echo "run-t1: [load-full] idle browse"
    node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "load-idle" \
      --runs 20 --out "$R/load/browse-idle.json" >"$R/load/browse-idle.log" 2>&1

    echo "run-t1: [load-full] warm-up sync (全量抓取，预期近零写入)"
    "$S/sync-all.sh" "$BACK" "$R/load/sync-warmup.json" || echo "run-t1: warm-up sync nonzero" >&2

    echo "run-t1: [load-full] daily round (限流窗口冷却)"
    sleep 40
    node "$S/advance-load.mjs" --rss "$RSS" --scenario "$SCEN/load-lib.json" \
      --mode daily --out "$R/load/advance-daily.json"
    node "$S/throughput-watch.mjs" --db "$DBS/load.sqlite" --api-url "$BACK" \
      --rss-log "$R/load/rss-state/rss-requests.jsonl" --duration-s 3600 \
      --interval-ms 5000 --out "$R/load/throughput-daily.jsonl" \
      >"$R/load/throughput-daily.done" 2>&1 &
    WATCH_PID=$!
    node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "load-daily" \
      --runs 20 --out "$R/load/browse-daily.json" >"$R/load/browse-daily.log" 2>&1 &
    BROWSE_PID=$!
    "$S/sync-all.sh" "$BACK" "$R/load/sync-daily.json" || echo "run-t1: daily sync nonzero" >&2
    wait "$BROWSE_PID" || true
    kill "$WATCH_PID" 2>/dev/null || true

    echo "run-t1: [load-full] history round (限流窗口冷却)"
    sleep 40
    node "$S/advance-load.mjs" --rss "$RSS" --scenario "$SCEN/load-lib.json" \
      --mode history --out "$R/load/advance-history.json"
    node "$S/throughput-watch.mjs" --db "$DBS/load.sqlite" --api-url "$BACK" \
      --rss-log "$R/load/rss-state/rss-requests.jsonl" --duration-s 3600 \
      --interval-ms 5000 --out "$R/load/throughput-history.jsonl" \
      >"$R/load/throughput-history.done" 2>&1 &
    WATCH_PID=$!
    node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "load-history" \
      --runs 20 --out "$R/load/browse-history.json" >"$R/load/browse-history.log" 2>&1 &
    BROWSE_PID=$!
    "$S/sync-all.sh" "$BACK" "$R/load/sync-history.json" || echo "run-t1: history sync nonzero" >&2
    wait "$BROWSE_PID" || true
    kill "$WATCH_PID" 2>/dev/null || true

    echo "run-t1: [load-full] after browse"
    node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "load-after" \
      --runs 20 --out "$R/load/browse-after.json" >"$R/load/browse-after.log" 2>&1
    echo "run-t1: [load-full] complete"
    ;;

  load-idle|load-daily|load-history|load-after)
    profile="${phase#load-}"
    case "$profile" in
      idle)
        stack_boot "$DBS/load.sqlite" "$SCEN/load-lib.json" "$R/load/rss-state" "$DBS/load.sqlite.episodes.json"
        node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "load-idle" \
          --runs 20 --out "$R/load/browse-idle.json" >"$R/load/browse-idle.log" 2>&1
        ;;
      daily|history)
        stack_boot "$DBS/load.sqlite" "$SCEN/load-lib.json" "$R/load/rss-state" "$DBS/load.sqlite.episodes.json"
        # 负载轮：先推进受控源（daily=每档+2新/+15修订+换址；history=全量+2新/+40修订/换址）
        node "$S/advance-load.mjs" --rss "$RSS" --scenario "$SCEN/load-lib.json" \
          --mode "$profile" --out "$R/load/advance-$profile.json"
        node "$S/throughput-watch.mjs" --db "$DBS/load.sqlite" --api-url "$BACK" \
          --rss-log "$R/load/rss-state/rss-requests.jsonl" --duration-s 3600 \
          --interval-ms 5000 --out "$R/load/throughput-$profile.jsonl" \
          >"$R/load/throughput-$profile.done" 2>&1 &
        WATCH_PID=$!
        node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "load-$profile" \
          --runs 20 --out "$R/load/browse-$profile.json" >"$R/load/browse-$profile.log" 2>&1 &
        BROWSE_PID=$!
        curl -sf -m 590 -X POST "$BACK/api/v1/sync/subscriptions" \
          -H "X-MagicPodcast-Confirmation: SYNC SUBSCRIPTIONS" >"$R/load/sync-$profile.json" || \
          echo "run-t1: sync $profile returned nonzero" >&2
        wait "$BROWSE_PID" || true
        kill "$WATCH_PID" 2>/dev/null || true
        ;;
      after)
        stack_boot "$DBS/load.sqlite" "$SCEN/load-lib.json" "$R/load/rss-state" "$DBS/load.sqlite.episodes.json"
        node "$S/browse-baseline.mjs" --base-url "$FRONT" --label "load-after" \
          --runs 20 --out "$R/load/browse-after.json" >"$R/load/browse-after.log" 2>&1
        ;;
    esac
    ;;

  *)
    echo "run-t1: unknown phase $phase" >&2
    exit 1
    ;;
esac
