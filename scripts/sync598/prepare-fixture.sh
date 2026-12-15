#!/usr/bin/env bash
# sync598 数据夹具准备。全部在私有目录操作，生产库只读。
#
# 子命令：
#   prepare-fixture.sh snapshot --out <base.sqlite> [--prod-db <path>]
#     以只读方式对生产库做 VACUUM INTO，得到冻结快照，记录 sha256 与行数。
#   prepare-fixture.sh derive-load --base <base.sqlite> --out <load.sqlite> \
#     --scenario <load-lib.json> --rss-base http://127.0.0.1:18730
#     复制快照为负载库，把所有订阅中节目的 feed_url 改写到受控 RSS 源
#     （lib-<podcast_id>），并生成与各节目实际单集数一致的 feed 场景。
#     之后可用 rss-server 的 /admin/advance 追加数千新增、上万修订。
#
# 安全边界：源库一律 file:...?mode=ro 打开；从不写生产库。

set -euo pipefail

usage() { grep '^#' "$0" | sed -n '2,20p'; exit 1; }

PROD_DB_DEFAULT="/Users/rookiestar/VSCode/Projects/MagicPodcast/backend/data/magicpodcast.db"

sub="${1:-}"; shift || true
case "$sub" in
  snapshot)
    out=""; prod_db="$PROD_DB_DEFAULT"
    while [ $# -gt 0 ]; do
      case "$1" in
        --out) out="$2"; shift 2;;
        --prod-db) prod_db="$2"; shift 2;;
        *) usage;;
      esac
    done
    [ -n "$out" ] || usage
    [ -f "$prod_db" ] || { echo "prepare-fixture: production db not found: $prod_db" >&2; exit 1; }
    mkdir -p "$(dirname "$out")"
    rm -f "$out"
    sqlite3 "file:$prod_db?mode=ro" "VACUUM INTO '$out'"
    episodes=$(sqlite3 "file:$out?mode=ro" "SELECT count(*) FROM episodes;")
    podcasts=$(sqlite3 "file:$out?mode=ro" "SELECT count(*) FROM podcasts;")
    subscribed=$(sqlite3 "file:$out?mode=ro" "SELECT count(*) FROM podcasts WHERE is_subscribed = 1 AND deleted_at IS NULL;")
    sha=$(shasum -a 256 "$out" | awk '{print $1}')
    cat > "$out.meta.json" <<EOF
{
  "capturedAt": "$(date +%Y-%m-%dT%H:%M:%S%z)",
  "sourceDb": "$prod_db",
  "method": "sqlite VACUUM INTO (read-only source)",
  "sha256": "$sha",
  "episodes": $episodes,
  "podcasts": $podcasts,
  "subscribedActivePodcasts": $subscribed,
  "note": "冻结快照，供 #598 各票共用；含真实个人数据，只留在受控私有目录，不入库不外发。"
}
EOF
    echo "prepare-fixture: snapshot $out (episodes=$episodes podcasts=$podcasts subscribed=$subscribed sha256=$sha)"
    ;;

  derive-load)
    base=""; out=""; scenario=""; rss_base=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --base) base="$2"; shift 2;;
        --out) out="$2"; shift 2;;
        --scenario) scenario="$2"; shift 2;;
        --rss-base) rss_base="$2"; shift 2;;
        *) usage;;
      esac
    done
    [ -n "$base" ] && [ -n "$out" ] && [ -n "$scenario" ] && [ -n "$rss_base" ] || usage
    [ -f "$base" ] || { echo "prepare-fixture: base snapshot not found: $base" >&2; exit 1; }
    mkdir -p "$(dirname "$out")" "$(dirname "$scenario")"
    rm -f "$out" "$out-wal" "$out-shm"
    cp "$base" "$out"

    # 负载库：只改写订阅中、未删除节目的 feed_url，指向受控源；单集等真实数据不动。
    sqlite3 "$out" <<SQL
UPDATE podcasts
SET feed_url = '$rss_base/feed/lib-' || id || '.xml'
WHERE is_subscribed = 1 AND deleted_at IS NULL;
SQL

    # 生成与每档节目实际单集数一致的 feed 场景（首轮同步应近乎零新增）。
    sqlite3 "$out" -json \
      "SELECT id, title, (SELECT count(*) FROM episodes e WHERE e.podcast_id = p.id AND e.deleted_at IS NULL) AS episodes FROM podcasts p WHERE is_subscribed = 1 AND deleted_at IS NULL;" \
      > "$out.podcasts.json"

    # 导出真实单集镜像（全字段）：lib-<id> feed 的既有条目沿用真实 guid/标题/
    # 发布时间/描述/内容/链接/音频/时长/图片/封装类型，保证首轮同步按 guid 命中
    # 既有行且 episodeNeedsUpdate 逐字段相等（零写入）；advance 追加合成新集、
    # 按比例换音频地址制造实质更新。
    sqlite3 "$out" -json \
      "SELECT podcast_id AS p, guid AS g, title AS t, strftime('%s', published_date) * 1000 AS d, medium_url AS a, enclosure_length AS l, enclosure_type AS e, show_notes AS n, content AS c, link AS k, image_url AS i, duration AS u FROM episodes WHERE deleted_at IS NULL AND guid IS NOT NULL AND guid != '' ORDER BY podcast_id, published_date DESC;" \
      > "$out.episodes.json"
    echo "derive-load: mirror episodes -> $out.episodes.json"
    node -e '
      const fs = require("node:fs");
      const rows = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
      const rssBase = process.argv[2];
      const scenarioPath = process.argv[3];
      const podcasts = rows.map((row) => ({
        slug: `lib-${row.id}`,
        title: `库载样刊 ${row.id}`,
        episodes: row.episodes,
      }));
      fs.writeFileSync(scenarioPath, JSON.stringify({
        baseTime: "2026-12-01T00:00:00+08:00",
        comment: "负载库受控源：每档节目集数=冻结快照中该节目实际单集数（lib-<id>）",
        podcasts,
      }, null, 2));
      console.error(`derive-load: wrote ${podcasts.length} feeds to ${scenarioPath}`);
    ' "$out.podcasts.json" "$rss_base" "$scenario"

    rewritten=$(sqlite3 "$out" "SELECT count(*) FROM podcasts WHERE feed_url LIKE '$rss_base/feed/lib-%';")
    echo "prepare-fixture: load db $out with $rewritten rewritten feeds"
    ;;

  *) usage;;
esac
