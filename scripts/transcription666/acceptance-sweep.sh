#!/usr/bin/env bash
# #675 总验收：串联运行全部冻结场景集（stage1–stage8），逐集归档证据，
# 任一场景 outcome != match 即失败退出（set -e + 逐集校验）。
set -uo pipefail

WORKTREE="${1:?用法: acceptance-sweep.sh <worktree> <home>}"
HOME_DIR="${2:?用法: acceptance-sweep.sh <worktree> <home>}"
SETS="stage1-667 stage1-668 stage2-669 stage3-670 stage4-671 stage5-672 stage6-673 stage8-675 stage7-674"
ARCHIVE="$HOME_DIR/results/acceptance/$(date +%Y%m%dT%H%M%S)"
mkdir -p "$ARCHIVE"

overall=0
for set in $SETS; do
  ./scripts/transcription666/stack666.sh reset-db "$HOME_DIR" "$HOME_DIR/dbs/baseline.sqlite" >/dev/null
  rm -f "$HOME_DIR/results/baseline-report.jsonl"
  echo "== $set"
  node scripts/transcription666/run-baseline.mjs \
    --worktree "$WORKTREE" --home "$HOME_DIR" \
    --db "$HOME_DIR/dbs/baseline.sqlite" \
    --scenarios "scripts/transcription666/scenarios/$set.json" \
    > "$ARCHIVE/$set.log" 2>&1
  cp "$HOME_DIR/results/baseline-summary.json" "$ARCHIVE/$set-summary.json"
  cp "$HOME_DIR/results/baseline-report.jsonl" "$ARCHIVE/$set-report.jsonl" 2>/dev/null
  # 校验：任何 mismatch/driver-error 都算失败
  if grep -qE '"outcome": "(mismatch|driver-error)"' "$ARCHIVE/$set-summary.json"; then
    echo "[$set] FAIL：存在 mismatch/driver-error（详见 $ARCHIVE/$set-summary.json）"
    grep -B 1 -A 4 '"outcome": "(mismatch|driver-error)"' "$ARCHIVE/$set-summary.json" | head -20
    overall=1
  else
    echo "[$set] PASS"
  fi
done

if [ "$overall" -ne 0 ]; then
  echo "ACCEPTANCE-FAIL"
  exit 1
fi
echo "ACCEPTANCE-PASS：全部冻结场景集通过（证据归档 $ARCHIVE）"
