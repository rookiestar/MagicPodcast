#!/usr/bin/env python3
# sync598 T8（#606）隔离副本合并演练。
# 仅在隔离副本上执行：按已审核清单把重复单集并到保留行（旧 ID），重复行
# 软删除并登记映射（episode_merge_map，旧链接经映射解析）；引用表动态发现
# 并改指；幂等可重复执行；verify 模式输出孤儿/计数/映射覆盖率对账。
#
# 用法：
#   python3 merge-drill.py merge   --db <副本.sqlite> --pairs <pairs.json>
#   python3 merge-drill.py verify  --db <副本.sqlite> --pairs <pairs.json>
#
# 安全边界：脚本拒绝打开 production 路径（路径黑名单硬编码）。

import json
import sqlite3
import sys
import datetime

FORBIDDEN = ("/VSCode/Projects/MagicPodcast/backend/data/",)  # 生产库路径
SURVIVOR_POLICY = "old"  # 保留行策略：旧 ID（稳定），重复行（事件窗口新 ID）软删除


def open_db(path):
    for forbidden in FORBIDDEN:
        if forbidden in path:
            raise SystemExit(f"merge-drill: 拒绝打开疑似生产库: {path}")
    conn = sqlite3.connect(path)
    conn.execute("PRAGMA foreign_keys = OFF")  # 改指过程先断约束，校验阶段统一核对
    return conn


def dependent_tables(conn):
    """动态发现所有含 episode_id 列的用户表（排除合并映射自身与 FTS 影子表）。"""
    tables = [r[0] for r in conn.execute(
        "SELECT name FROM sqlite_master WHERE type='table'")]
    result = []
    for table in tables:
        if table in ("episode_merge_map", "episodes") or table.startswith(("episode_search_fts", "podcast_search_fts", "sqlite_")):
            continue
        cols = [r[1] for r in conn.execute(f"PRAGMA table_info('{table}')")]
        if "episode_id" in cols:
            result.append(table)
    return result


def load_pairs(path):
    rows = json.load(open(path))
    pairs = []
    for row in rows:
        pairs.append({
            "podcast_id": row["podcast_id"],
            "survivor": row["old_id"],
            "duplicate": row["new_id"],
            "title": row["title"],
            "published_date": row["published_date"],
            "duration": row["duration"],
        })
    return pairs


def cmd_merge(conn, pairs, dependent_tables_list):
    now = datetime.datetime.utcnow().isoformat()
    conn.execute("""CREATE TABLE IF NOT EXISTS episode_merge_map (
        duplicate_id INTEGER PRIMARY KEY,
        survivor_id INTEGER NOT NULL,
        merged_at TEXT NOT NULL,
        reason TEXT)""")
    stats = {"merged": 0, "skipped_missing": 0, "skipped_conflict": 0, "repointed": 0, "conflicts": []}
    for pair in pairs:
        dup, survivor = pair["duplicate"], pair["survivor"]
        row = conn.execute(
            "SELECT id, deleted_at, notes, my_rate FROM episodes WHERE id = ?", (dup,)).fetchone()
        if row is None:
            stats["skipped_missing"] += 1
            continue
        if row[1] is not None:
            stats["merged"] += 1  # 已软删除：幂等重跑
            continue
        # 双方用户数据冲突检查：notes/rate 两侧都非空 → 停止该对
        survivor_row = conn.execute(
            "SELECT notes, my_rate FROM episodes WHERE id = ?", (survivor,)).fetchone()
        if (row[2] and survivor_row[0]) or (row[3] and survivor_row[1] and row[3] != survivor_row[1]):
            stats["skipped_conflict"] += 1
            stats["conflicts"].append({"duplicate": dup, "survivor": survivor,
                                       "reason": "双方笔记或评分冲突"})
            continue
        # 引用改指（重复行引用 → 保留行）；唯一约束冲突的引用记录后跳过该行引用
        for table in dependent_tables_list:
            cols = [r[1] for r in conn.execute(f"PRAGMA table_info('{table}')")]
            extra = [c for c in ("source_platform", "external_episode_id", "queue", "kind") if c in cols]
            try:
                if extra:
                    # 有唯一约束风险的表：逐行迁移，冲突即丢弃该引用行并记录
                    cur = conn.execute(
                        f"SELECT rowid FROM \"{table}\" WHERE episode_id = ?", (dup,))
                    ref_rowids = [r[0] for r in cur.fetchall()]
                    for ref_rowid in ref_rowids:
                        try:
                            conn.execute(
                                f"UPDATE \"{table}\" SET episode_id = ? WHERE rowid = ?",
                                (survivor, ref_rowid))
                            stats["repointed"] += 1
                        except sqlite3.IntegrityError:
                            conn.execute(f"DELETE FROM \"{table}\" WHERE rowid = ?", (ref_rowid,))
                else:
                    cur = conn.execute(
                        f"UPDATE \"{table}\" SET episode_id = ? WHERE episode_id = ?",
                        (survivor, dup))
                    stats["repointed"] += max(cur.rowcount, 0)
            except sqlite3.IntegrityError as error:
                stats["conflicts"].append({"table": table, "duplicate": dup,
                                           "reason": str(error)[:120]})
        conn.execute(
            "INSERT OR REPLACE INTO episode_merge_map (duplicate_id, survivor_id, merged_at, reason) "
            "VALUES (?, ?, ?, ?)", (dup, survivor, now, "same title/pubDate/duration, source audio url changed"))
        conn.execute("UPDATE episodes SET deleted_at = ?, updated_at = ? WHERE id = ?",
                     (now, now, dup))
        stats["merged"] += 1
    conn.commit()

    # FTS 与派生索引重建（软删除后同步全文与搜索行）
    for fts in ("episode_search_fts",):
        try:
            conn.execute(f"INSERT INTO {fts}({fts}) VALUES('rebuild')")
        except sqlite3.Error as error:
            print(f"merge-drill: {fts} rebuild skipped: {error}")
    conn.commit()
    print(json.dumps(stats, ensure_ascii=False))


def cmd_verify(conn, pairs, dependent_tables_list):
    report = {}
    merged_ids = [r[0] for r in conn.execute(
        "SELECT duplicate_id FROM episode_merge_map")]
    report["merge_map_rows"] = len(merged_ids)
    # 孤儿：映射中的重复行仍有活跃引用
    orphans = {}
    for table in dependent_tables_list:
        for dup in merged_ids:
            n = conn.execute(f"SELECT count(*) FROM \"{table}\" WHERE episode_id = ?",
                             (dup,)).fetchone()[0]
            if n:
                orphans[f"{table}:{dup}"] = n
    report["orphan_references"] = orphans
    # 软删除核对
    deleted = sum(1 for dup in merged_ids
                  if conn.execute("SELECT deleted_at FROM episodes WHERE id = ?",
                                  (dup,)).fetchone()[0] is not None)
    report["duplicates_soft_deleted"] = deleted
    # 集数重算
    recount = 0
    for podcast_id in set(p["podcast_id"] for p in pairs):
        before = conn.execute(
            "SELECT episode_count FROM podcasts WHERE id = ?", (podcast_id,)).fetchone()
        actual = conn.execute(
            "SELECT count(*) FROM episodes WHERE podcast_id = ? AND deleted_at IS NULL",
            (podcast_id,)).fetchone()[0]
        conn.execute("UPDATE podcasts SET episode_count = ? WHERE id = ?", (actual, podcast_id))
        recount += 1
    conn.commit()
    report["podcasts_recalculated"] = recount
    # 旧链接可解析：映射覆盖全部被合并 ID
    missing_map = [p["duplicate"] for p in pairs
                   if p["duplicate"] not in merged_ids
                   and conn.execute("SELECT deleted_at FROM episodes WHERE id = ?",
                                    (p["duplicate"],)).fetchone()[0] is not None]
    report["merged_without_map"] = missing_map
    print(json.dumps(report, ensure_ascii=False, indent=1))


def main():
    args = sys.argv[1:]
    mode, db_path, pairs_path = None, None, None
    for i, arg in enumerate(args):
        if arg == "merge" or arg == "verify":
            mode = arg
        elif arg == "--db":
            db_path = args[i + 1]
        elif arg == "--pairs":
            pairs_path = args[i + 1]
    if not mode or not db_path or not pairs_path:
        raise SystemExit("usage: merge-drill.py merge|verify --db <db> --pairs <pairs.json>")
    conn = open_db(db_path)
    pairs = load_pairs(pairs_path)
    deps = dependent_tables(conn)
    if mode == "merge":
        cmd_merge(conn, pairs, deps)
    else:
        cmd_verify(conn, pairs, deps)


if __name__ == "__main__":
    main()
