#!/usr/bin/env bash
# #676 生产观察收集器：分来源统计新增判断的实际运行表现。
# 在生产 Mac mini 上运行（ production 数据 Profile 所在主机）：
#   ./scripts/observe-676.sh [--since "2026-12-19 09:00:00"]
# 输出 JSON 摘要与逐类计数；只读，不写任何数据。
set -euo pipefail
SINCE="${1:-}"
DB="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/backend/data/magicpodcast.db"
# 生产库路径若不同，用 PROD_DB 覆盖。
DB="${PROD_DB:-$DB}"
SINCE_CLAUSE=""
if [ -n "$SINCE" ]; then SINCE_CLAUSE="AND occurred_at >= '$SINCE'"; fi

query() { sqlite3 -json "file:$DB?mode=ro" "$1"; }

echo "== 加工运行分来源统计 =="
query "SELECT trigger_source, status, error_code, COUNT(*) AS n
  FROM episode_processing_runs
  WHERE created_at >= COALESCE(NULLIF('$SINCE',''), '2026-12-19')
  GROUP BY trigger_source, status, error_code ORDER BY n DESC" || true

echo "== 兼容/识别类事件（兼容成功=新格式落位） =="
query "SELECT asset.media_type, asset.extension, COUNT(*) AS n
  FROM episode_audio_assets asset
  WHERE asset.ready_at >= COALESCE(NULLIF('$SINCE',''), '2026-12-19')
  GROUP BY asset.media_type, asset.extension ORDER BY n DESC" || true

echo "== 偏短/复核/重复失败标记 =="
query "SELECT
    SUM(CASE WHEN duration_flagged_at IS NOT NULL THEN 1 ELSE 0 END) AS duration_flagged,
    SUM(CASE WHEN decode_failed_at IS NOT NULL THEN 1 ELSE 0 END) AS decode_failed,
    SUM(CASE WHEN retry_after_seconds > 0 THEN 1 ELSE 0 END) AS rate_hinted
  FROM episode_audio_assets
  WHERE updated_at >= COALESCE(NULLIF('$SINCE',''), '2026-12-19')" || true

echo "== 时间轴越界阻止 =="
query "SELECT COUNT(*) AS n FROM episode_processing_runs
  WHERE error_code = 'transcript_timeline_out_of_range'
    AND created_at >= COALESCE(NULLIF('$SINCE',''), '2026-12-19')" || true

echo "== 成果切换与逐字稿可读性 =="
query "SELECT COUNT(*) AS sets, SUM(CASE WHEN is_current THEN 1 ELSE 0 END) AS current
  FROM episode_artifact_sets
  WHERE created_at >= COALESCE(NULLIF('$SINCE',''), '2026-12-19')" || true
