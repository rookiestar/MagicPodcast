#!/usr/bin/env bash
# 触发「同步已关注节目」，带 429 限流退避。
# 用法：sync-all.sh <back-url> <out.json> [timeout-seconds]

set -euo pipefail
back="${1:?back-url required}"
out="${2:?out path required}"
timeout="${3:-1800}"

for attempt in 1 2 3 4; do
  code=$(curl -s -o "$out" -w "%{http_code}" -m "$timeout" \
    -X POST "$back/api/v1/sync/subscriptions" \
    -H "X-MagicPodcast-Confirmation: SYNC SUBSCRIPTIONS" || echo 000)
  if [ "$code" = "200" ]; then
    echo "sync-all: 200 after attempt $attempt"
    exit 0
  fi
  if [ "$code" = "429" ]; then
    wait_s=$(python3 -c "
import json
try:
    body = json.load(open('$out'))
    print(body['error']['details'].get('retry_after_seconds', 40) + 2)
except Exception:
    print(40)
")
    echo "sync-all: 429, waiting ${wait_s}s (attempt $attempt)" >&2
    sleep "$wait_s"
    continue
  fi
  echo "sync-all: unexpected HTTP $code (attempt $attempt)" >&2
  sleep 5
done
echo "sync-all: giving up after 4 attempts" >&2
exit 1
