"""Read #915 evidence without starting the application or applying migrations."""

import argparse
import json
import sqlite3
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description="单集资料变更明细和按原因汇总，时间为 UTC 毫秒，范围左闭右开")
    parser.add_argument("database", type=Path)
    parser.add_argument("--episode", type=int)
    parser.add_argument("--podcast", type=int)
    parser.add_argument("--batch", help="批次编号或 job:任务编号")
    parser.add_argument("--from-ms", type=int)
    parser.add_argument("--until-ms", type=int)
    parser.add_argument("--summary", action="store_true")
    args = parser.parse_args()
    conditions = []
    values = []
    for predicate, value in (
        ("episode_id=?", args.episode),
        ("podcast_id=?", args.podcast),
        ("batch=?", args.batch),
        ("changed_ms>=?", args.from_ms),
        ("changed_ms<?", args.until_ms),
    ):
        if value is not None:
            conditions.append(predicate)
            values.append(value)
    if not conditions:
        parser.error("至少提供一个单集、节目、批次或时间范围")
    where = " AND ".join(conditions)
    if args.summary:
        query = f"""SELECT batch, source, reason, count(*) AS changes,
                    count(distinct episode_id) AS episodes FROM episode_changes
                    WHERE {where} GROUP BY batch, source, reason ORDER BY min(id)"""
    else:
        query = f"""SELECT id, episode_id, podcast_id, batch, source, changed_ms,
                    fields, triggers, reason, rule_version, before_ms, after_ms
                    FROM episode_changes WHERE {where} ORDER BY changed_ms,id"""
    db = sqlite3.connect(args.database.resolve(strict=True).as_uri() + "?mode=ro", uri=True)
    try:
        db.row_factory = sqlite3.Row
        db.execute("PRAGMA query_only=ON")
        for row in db.execute(query, values):
            print(json.dumps(dict(row), ensure_ascii=False))
    finally:
        db.close()


if __name__ == "__main__":
    main()
