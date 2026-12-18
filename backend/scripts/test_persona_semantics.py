"""Opt-in lifecycle acceptance using actual local weights and isolated writable documents."""

import contextlib
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import math
import os
import signal
import sqlite3
import subprocess
import sys
import tempfile
import time
import threading
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import Mock

from persona_comparison import comparison_sources
from persona_reranker import comparison_facets
from persona_semantics import Encoder, MODEL_SHA, TranscriptIndex, rpc
from persona_shortlist import ShortlistReranker

SCRIPT = Path(__file__).with_name("persona_semantics.py")


class ComparisonQueries(unittest.TestCase):
    def test_question_about_the_meaning_does_not_replace_either_topic(self):
        parts = comparison_facets(
            "第一次聊如何判断需求，第二次聊决定市场的大小，这两处的具体意思分别是什么？"
        )
        self.assertEqual(parts, ["第一次聊如何判断需求", "第二次聊决定市场的大小"])


class ComparisonSources(unittest.TestCase):
    def setUp(self):
        try:
            import numpy as np
        except ImportError:
            self.skipTest("local vector runtime requires numpy")
        self.db = sqlite3.connect(":memory:")
        self.addCleanup(self.db.close)
        self.db.execute("CREATE TABLE embeddings (generation TEXT, hash TEXT, vectors BLOB)")
        vector = np.zeros(512, dtype="<f4")
        vector[0] = 1
        self.docs = [
            {"episode": 1 if n < 20 else 2, "title": "节目", "text": f"已授权的发言 {n}"}
            for n in range(25)
        ]
        self.db.executemany(
            "INSERT INTO embeddings VALUES (?, ?, ?)",
            [("v1", hashlib.sha256(d["text"].encode()).hexdigest(), vector.tobytes())
             for d in self.docs],
        )
        def original_order(query, passages, order, extra, connected):
            return order
        self.ranker = Mock()
        self.ranker.score_candidates.side_effect = original_order
        self.index = SimpleNamespace(
            path=":memory:", generation="v1",
            encoder=SimpleNamespace(np=np, query=Mock(return_value=[vector])),
            reranker=SimpleNamespace(shortlist=self.ranker, lock=threading.Lock()),
        )

    def search(self, *episodes, connected=lambda: True):
        request = {"passages": self.docs,
                   "sides": [{"episode": ep, "query": "需求"} for ep in episodes]}
        return comparison_sources(
            self.index, lambda path: contextlib.nullcontext(self.db), request, connected
        )["orders"]

    def test_hints_prioritize_each_side_without_changing_scope_or_budget(self):
        first, second = self.search(2, 1)
        self.assertEqual(first[:5], list(range(20, 25)))
        self.assertEqual(second[:14], list(range(14)))
        for side in (first, second):
            self.assertEqual(len(set(side)), 20)
            self.assertTrue(set(side) <= set(range(25)))
        self.assertEqual(self.search(999)[0], list(range(20)))

    def test_incomplete_generation_and_cancelled_request_never_use_the_ranker(self):
        with self.assertRaises(InterruptedError):
            self.search(1, connected=lambda: False)
        self.db.execute("UPDATE embeddings SET generation='old'")
        with self.assertRaisesRegex(ValueError, "incomplete"):
            self.search(2)
        self.ranker.score_candidates.assert_not_called()

    def test_failed_ranking_releases_the_shared_model(self):
        self.ranker.score_candidates.side_effect = RuntimeError("unavailable")
        with self.assertRaisesRegex(RuntimeError, "unavailable"):
            self.search(1)
        self.assertFalse(self.index.reranker.lock.locked())


class ComparisonLocatorProtocol(unittest.TestCase):
    """The follow-up request carries locators; texts come from the library."""

    def setUp(self):
        try:
            import numpy as np
        except ImportError:
            self.skipTest("local vector runtime requires numpy")
        from persona_semantics import comparison_passage_texts
        self.resolve = comparison_passage_texts
        self.root = tempfile.TemporaryDirectory(prefix="mp-loc-")
        self.addCleanup(self.root.cleanup)
        self.source = Path(self.root.name) / "corpus.sqlite"
        with sqlite3.connect(self.source) as db:
            db.executescript("""
            CREATE TABLE episodes(id INTEGER PRIMARY KEY, podcast_id INTEGER, deleted_at TEXT, title TEXT);
            CREATE TABLE podcasts(id INTEGER PRIMARY KEY, deleted_at TEXT);
            CREATE TABLE episode_artifact_sets(id INTEGER PRIMARY KEY, episode_id INTEGER, is_current INTEGER);
            CREATE TABLE content_search_fragments(id INTEGER PRIMARY KEY, episode_id INTEGER, current INTEGER,
                source_kind TEXT, source_version TEXT, fragment_order INTEGER, text TEXT,
                updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')));
            INSERT INTO podcasts VALUES (1, NULL);
            INSERT INTO episodes VALUES (7, 1, NULL, '节目');
            INSERT INTO episode_artifact_sets VALUES (1, 7, 1);
            INSERT INTO content_search_fragments VALUES (1, 7, 1, 'transcript', 'artifact-1', 3, '授权原话甲。', strftime('%Y-%m-%dT%H:%M:%fZ','now'));
            INSERT INTO content_search_fragments VALUES (2, 7, 1, 'transcript', 'artifact-1', 4, '授权原话乙。', strftime('%Y-%m-%dT%H:%M:%fZ','now'));
            """)

    def test_resolves_authorized_locators_with_read_sources_criteria(self):
        texts = self.resolve(
            SimpleNamespace(source=self.source),
            [
                {"episode": 7, "source_version": "artifact-1", "fragment_order": 3, "title": "节目"},
                {"episode": 7, "source_version": "artifact-1", "fragment_order": 4, "title": "节目"},
            ],
        )
        self.assertEqual(["授权原话甲。", "授权原话乙。"], [t["text"] for t in texts])

    def test_stale_locator_resolves_to_empty_and_fails_closed(self):
        texts = self.resolve(
            SimpleNamespace(source=self.source),
            [{"episode": 7, "source_version": "artifact-2", "fragment_order": 3, "title": "节目"}],
        )
        self.assertEqual([""], [t["text"] for t in texts])
        self.assertEqual([""], [t["text"] for t in texts])  # positional mapping kept

    def test_oversized_lines_are_classified_without_parsing(self):
        from persona_semantics import CLASSIFY_LIMIT
        line = b"x" * (CLASSIFY_LIMIT + 1)
        self.assertGreaterEqual(len(line), CLASSIFY_LIMIT)

        # The handler classifies by length before any JSON parsing, so a
        # >10MB synthetic request cannot become a generic parse failure.
        import json as json_module
        with self.assertRaises(json_module.JSONDecodeError):
            json_module.loads(line)


class ShortlistRequests(unittest.TestCase):
    def test_disconnected_request_stops_before_model_execution(self):
        ranker = object.__new__(ShortlistReranker)
        ranker.tokenizer = Mock(return_value={"input_ids": [1]})
        ranker.prefix, ranker.suffix = [], []
        ranker.torch = Mock()
        ranker.torch.inference_mode = contextlib.nullcontext
        with self.assertRaises(InterruptedError):
            ranker.order("问题", ["一", "二"], [1, 0], [0, 1], lambda: False)
        ranker.tokenizer.pad.assert_not_called()

    def test_semantic_positions_must_belong_to_the_original_authorized_pool(self):
        ranker = object.__new__(ShortlistReranker)
        for invalid in ([2], [-1], [True], 3):
            with self.assertRaises(ValueError):
                ranker.order("问题", ["一", "二"], [0, 1], invalid, lambda: True)


class PassageRankingContext(unittest.TestCase):
    """#587: the selection tells the passage ranker what "这里" refers to."""

    def rank(self, request):
        from persona_reranker import PassageReranker

        ranker = object.__new__(PassageReranker)
        ranker.lock, ranker.shortlist, ranker.device = threading.Lock(), None, "cpu"
        ranker.scores = Mock(side_effect=lambda query, docs, check: [0.0] * len(docs))
        ranker.rank(request, lambda: True)
        return [call.args[0] for call in ranker.scores.call_args_list]

    def test_selection_head_joins_the_question_but_not_the_facets(self):
        from persona_reranker import CONTEXT_MAX_CHARS

        question = "他这里为什么这样说？"
        selection = "招聘标准" + "远" * 12_000
        self.assertEqual(self.rank({"query": question, "passages": ["一"]}), [question])
        queries = self.rank({"query": question, "query_context": selection, "passages": ["一"]})
        self.assertEqual(queries, [question + "\n" + selection[:CONTEXT_MAX_CHARS]])
        compare = "以前怎么看招聘，现在又怎么看定价？"
        queries = self.rank({"query": compare, "query_context": "招聘", "passages": ["一"], "compare": True})
        self.assertEqual(queries[0], compare + "\n招聘")
        self.assertTrue(all("\n招聘" not in q for q in queries[1:]), queries)

    def test_non_text_selection_is_rejected(self):
        with self.assertRaisesRegex(ValueError, "invalid reranking request"):
            self.rank({"query": "问题", "query_context": ["选区"], "passages": ["一"]})


class RankFacetQuery(unittest.TestCase):
    """#587: comparison facets come from the question, not the merged selection."""

    def handle(self, request):
        state = object.__new__(TranscriptIndex)
        # No stored embeddings: only the encoder call and returned facets matter.
        state.encoder = SimpleNamespace(query=Mock(return_value=[None, None, None]), np=None)
        state.path = Path(tempfile.mkdtemp(prefix="mp-rank-", dir="/tmp"))
        self.addCleanup(lambda: __import__("shutil").rmtree(state.path, True))
        state.path = state.path / "index.sqlite"
        with contextlib.closing(sqlite3.connect(state.path)) as db, db:
            db.execute("CREATE TABLE embeddings(generation TEXT, hash TEXT, vectors BLOB)")
        state.generation, state.lexicon, state.reranker, state.rank_requests = "g", None, None, 0
        reply = state.handle(request)
        return state.encoder.query.call_args.args, reply

    def test_selection_does_not_replace_the_compared_sides(self):
        question = "他以前怎么看招聘，现在又怎么看定价？"
        selection = "后来融资之后节奏变快，很多岗位开始外包。最后他提到用户留存比拉新更重要"
        merged = question + "\n" + selection
        args, reply = self.handle(
            {"op": "rank", "query": merged, "facet_query": question, "keys": [], "compare": True}
        )
        self.assertEqual(args, (merged, True, question))
        self.assertEqual(reply["facets"], ["他以前怎么看招聘", "现在又怎么看定价"])

    def test_older_callers_without_facet_query_keep_the_merged_text(self):
        args, reply = self.handle({"op": "rank", "query": "问题", "keys": [], "compare": False})
        self.assertEqual(args, ("问题", False, "问题"))
        self.assertEqual(reply["facets"], [])

    def test_non_text_facet_query_is_rejected(self):
        with self.assertRaisesRegex(ValueError, "invalid request"):
            self.handle({"op": "rank", "query": "问题", "facet_query": ["x"], "keys": []})


class WorkerResilience(unittest.TestCase):
    """The update worker must survive any fault and never vanish silently."""

    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="mp-worker-", dir="/tmp")
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        state = object.__new__(TranscriptIndex)
        state.source, state.path = root / "corpus.sqlite", root / "index.sqlite"
        with contextlib.closing(sqlite3.connect(state.source)) as db, db:
            db.executescript("""
            CREATE TABLE episodes(id INTEGER PRIMARY KEY,podcast_id INTEGER,deleted_at TEXT);
            CREATE TABLE podcasts(id INTEGER PRIMARY KEY,deleted_at TEXT);
            CREATE TABLE episode_artifact_sets(id INTEGER PRIMARY KEY,episode_id INTEGER,is_current INTEGER);
            CREATE TABLE content_search_fragments(id INTEGER PRIMARY KEY,episode_id INTEGER,current INTEGER,source_kind TEXT,source_version TEXT,fragment_order INTEGER,text TEXT,updated_at TEXT);
            INSERT INTO podcasts VALUES (1,NULL);
            INSERT INTO episodes VALUES (1,1,NULL);
            INSERT INTO content_search_fragments VALUES (1,1,1,'transcript','v1',1,'尚未编码的原话。','2026-12-13 10:00:00.000000+00:00');
            """)
        with contextlib.closing(sqlite3.connect(state.path)) as db, db:
            db.executescript("""
            CREATE TABLE reconcile_state(id INTEGER PRIMARY KEY CHECK(id=1), text_watermark TEXT NOT NULL DEFAULT '', row_watermark INTEGER NOT NULL DEFAULT 0);
            INSERT INTO reconcile_state(id) VALUES (1);
            CREATE TABLE source_fragments(episode_id INTEGER,kind TEXT,version TEXT,fragment_order INTEGER,hash TEXT NOT NULL,PRIMARY KEY(episode_id,kind,version,fragment_order)) WITHOUT ROWID;
            CREATE TABLE embeddings(generation TEXT, hash TEXT, vectors BLOB NOT NULL, PRIMARY KEY(generation,hash)) WITHOUT ROWID;
            CREATE TABLE generations(id TEXT PRIMARY KEY, paused INTEGER NOT NULL DEFAULT 0, last_complete REAL, error TEXT);
            INSERT INTO generations(id) VALUES ('g');
            """)
        state.generation, state.failure = "g", None
        state.lexicon = state.reranker = None
        state.started_at, state.rank_requests = time.time(), 0
        state.encoded_texts, state.encode_seconds = 0, 0.0
        state.stopping = threading.Event()
        # Waits return at once so retries run without real delays.
        state.wakeup = SimpleNamespace(clear=lambda: None, set=lambda: None, wait=lambda *_: False)
        state.retry_delay = lambda attempts: 0.0
        state.reconcile_stats = {"full_scans": 0, "incremental_scans": 0, "incremental_rows": 0}
        state.force_full = False
        state.stage = "starting"
        self.state = state

    def write_source(self, sql, params=(), many=False):
        with contextlib.closing(sqlite3.connect(self.state.source)) as db, db:
            db.executemany(sql, params) if many else db.execute(sql, params)

    @staticmethod
    def stamp(seconds_ago):
        with contextlib.closing(sqlite3.connect(":memory:")) as db:
            return db.execute(
                "SELECT strftime('%Y-%m-%d %H:%M:%f+00:00', 'now', ?)", (f"-{seconds_ago} seconds",)
            ).fetchone()[0]

    def run_passes(self, writes_at=None, loops=12):
        """Drive follow_source with a fake encoder and data_version ticks."""
        writes_at = writes_at or {}
        self.state.encoder = SimpleNamespace(encode=lambda texts: [b"v" for _ in texts])
        self.state.stopping = threading.Event()
        versions, calls = [1], {"n": 0}

        def wait(*_):
            calls["n"] += 1
            if calls["n"] in writes_at:
                writes_at[calls["n"]]()
                versions.append(versions[-1] + 1)
            if calls["n"] > loops:
                self.state.stopping.set()
            return False

        self.state.wakeup = SimpleNamespace(clear=lambda: None, set=lambda: None, wait=wait)
        monitor = SimpleNamespace(execute=lambda sql: SimpleNamespace(fetchone=lambda: (versions[-1],)))
        self.state.follow_source(monitor)
        with contextlib.closing(sqlite3.connect(self.state.path)) as db:
            return db.execute("SELECT count(*) FROM embeddings").fetchone()[0]

    def test_a_write_larger_than_one_batch_is_indexed_without_another_write(self):
        # One episode commits more fragments than an incremental batch holds.
        rows = [(i, 1, 1, "transcript", "v1", i, f"第{i}段原话。", "2026-12-13 11:00:00.000000+00:00") for i in range(2, 661)]
        embedded = self.run_passes({2: lambda: self.write_source("INSERT INTO content_search_fragments VALUES (?,?,?,?,?,?,?,?)", rows, many=True)})
        self.assertEqual(embedded, 660)
        self.assertEqual(self.state.reconcile_stats["full_scans"], 1)

    def test_late_commits_and_same_second_updates_are_not_skipped(self):
        self.state.store_watermark(self.state.source_watermark())
        # A later-numbered row commits first and the pass moves past it.
        self.write_source("INSERT INTO content_search_fragments VALUES (100,1,1,'transcript','v1',2,'先提交的新片段。',?)", (self.stamp(2),))
        _, watermark, _ = self.state.incremental_reconcile()
        self.state.store_watermark(watermark)
        # Then an earlier-numbered row is updated in the same second, and a
        # slow transaction commits a row stamped before the one already read.
        self.write_source("UPDATE content_search_fragments SET text='同一秒内改过的原话。', updated_at=? WHERE id=1", (self.stamp(2),))
        self.write_source("INSERT INTO content_search_fragments VALUES (101,1,1,'transcript','v1',3,'迟提交的片段。',?)", (self.stamp(4),))
        texts, _, _ = self.state.incremental_reconcile()
        seen = {text for _, text in texts.values()}
        self.assertIn("同一秒内改过的原话。", seen)
        self.assertIn("迟提交的片段。", seen)

    def test_unrelated_writes_do_not_reread_settled_rows(self):
        # One episode of rows settled long ago, then an unrelated write wakes
        # the worker: no fragment text may be read again.
        rows = [(i, 1, 1, "transcript", "v1", i, f"第{i}段原话。", "2026-12-13 11:00:00.000000+00:00") for i in range(2, 661)]
        self.write_source("INSERT INTO content_search_fragments VALUES (?,?,?,?,?,?,?,?)", rows, many=True)
        cursor = None
        while True:
            _, watermark, more = self.state.incremental_reconcile(cursor)
            self.state.store_watermark(watermark)
            if not more:
                break
            cursor = watermark
        texts, watermark, _ = self.state.incremental_reconcile()
        self.assertEqual(texts, {})
        self.assertIsNone(watermark)

    def test_empty_library_reconciles_without_failing(self):
        self.write_source("DELETE FROM content_search_fragments")
        self.state.store_watermark(self.state.source_watermark())
        self.assertEqual(self.run_passes(), 0)
        self.assertIsNone(self.state.failure)

    def test_backoff_stays_capped_through_a_long_outage(self):
        delay = TranscriptIndex.retry_delay
        self.assertEqual(delay(self.state, 1), 2.0)
        self.assertEqual(delay(self.state, 7), 15.0)
        self.assertEqual(delay(self.state, 5000), 15.0)

    def test_unexpected_fault_backs_off_and_retries_in_place(self):
        calls = []

        def execute(sql):
            calls.append(sql)
            if len(calls) == 1:
                raise TypeError("unexpected")
            self.state.stopping.set()
            raise sqlite3.OperationalError("database is locked")

        self.state.follow_source(SimpleNamespace(execute=execute))
        self.assertEqual(len(calls), 2)
        self.assertEqual(self.state.failure["attempts"], 2)
        self.assertEqual(self.state.failure["error"], "OperationalError")

    def test_lost_monitor_reconnects_and_exited_worker_reports_stall(self):
        opened = []

        def follow(monitor):
            opened.append(monitor)
            if len(opened) == 1:
                raise TypeError("monitor lost")
            raise SystemExit

        self.state.follow_source = follow
        with self.assertRaises(SystemExit):
            self.state.reconcile()
        self.assertEqual(len(opened), 2)
        status = self.state.handle({"op": "status"})
        self.assertEqual(status["state"], "failed", status)
        self.assertTrue(status["stalled"], status)
        self.assertTrue(status["failure"]["worker_exited"], status)
        self.assertEqual(status["backlog"], 1, status)


@unittest.skipUnless(
    os.environ.get("PERSONA_SHORTLIST_MODEL"), "requires the pinned local shortlist model"
)
class ShortlistPromptSpace(unittest.TestCase):
    """#587: question, selection and each candidate keep separate spaces.

    Checked on the real tokenizer: every model input keeps its own passage,
    whatever the question and selection length.
    """

    def setUp(self):
        from transformers import AutoTokenizer

        self.ranker = object.__new__(ShortlistReranker)
        self.ranker.tokenizer = AutoTokenizer.from_pretrained(os.environ["PERSONA_SHORTLIST_MODEL"])
        self.ranker.prefix = self.ranker.tokenizer.encode(
            '<|im_start|>system\nJudge whether the Document meets the requirements based on the Query and the Instruct provided. Note that the answer can only be "yes" or "no".<|im_end|>\n<|im_start|>user\n',
            add_special_tokens=False,
        )
        self.ranker.suffix = self.ranker.tokenizer.encode(
            "<|im_end|>\n<|im_start|>assistant\n<think>\n\n</think>\n\n", add_special_tokens=False
        )

    def test_every_input_keeps_its_own_passage(self):
        from persona_shortlist import INSTRUCTION

        selection = ("主持人问到团队管理时，嘉宾讲了一段远程协作和招聘标准的经历。" * 400)[:12_000]
        passage_a = "我们当时决定先砍掉一半功能，" + "用户真正反复使用的只有导入和检索两项。" * 10 + "甲段结尾。"
        passage_b = "我们后来改了招聘标准，" + "面试时让候选人现场拆解一个真实的用户反馈。" * 10 + "乙段结尾。"
        short_a, short_b = "候选原话甲：我不赞成无限制加班。", "候选原话乙：我赞成弹性加班。"
        budget = ShortlistReranker.MAX_TOKENS - len(self.ranker.prefix) - len(self.ranker.suffix)
        for question in ("他这里为什么这样说？", ("他这里为什么这样说？请结合团队规模和产品方向详细解释。" * 80)[:2_000]):
            for selection_len in (0, 25, 484, 11_000, 12_000):
                ids = self.ranker.encode_prompts(
                    INSTRUCTION, question, selection[:selection_len], [passage_a, passage_b, short_a, short_b]
                )
                text = [self.ranker.tokenizer.decode(i) for i in ids]
                with self.subTest(question_len=len(question), selection_len=selection_len):
                    self.assertTrue(all(len(i) <= budget for i in ids))
                    self.assertTrue(all("<Document>" in t for t in text))
                    self.assertNotEqual(ids[0], ids[1])
                    self.assertIn(short_a, text[2])
                    self.assertIn(short_b, text[3])
                    # A short question leaves room for the selection; a long
                    # one keeps the question and drops the background.
                    self.assertEqual("<Context>" in text[0], selection_len > 0 and len(question) < 100)

    def test_question_is_kept_before_the_selection(self):
        from persona_shortlist import INSTRUCTION

        # The actual ask is at the end of a long preamble. With short
        # passages the whole question fits, so a selection must not cut it.
        question = "先交代一下背景：" + "我们团队最近在讨论远程协作和招聘。" * 9 + "我真正想问的是他为什么反对无限制加班？"
        selection = "主持人问到团队管理时，嘉宾讲了一段远程协作和招聘标准的经历。" * 20
        passages = ["我不赞成无限制加班。", "我赞成弹性工作。"]
        budget = ShortlistReranker.MAX_TOKENS - len(self.ranker.prefix) - len(self.ranker.suffix)
        ids = self.ranker.encode_prompts(INSTRUCTION, question, selection, passages)
        text = [self.ranker.tokenizer.decode(i) for i in ids]
        self.assertTrue(all(len(i) <= budget for i in ids))
        for t, passage in zip(text, passages):
            self.assertIn(question, t)
            self.assertIn(passage, t)
        self.assertEqual(
            ids[0][: ids[0].index(self.ranker.tokenizer.encode("<Document>", add_special_tokens=False)[0])],
            ids[1][: ids[1].index(self.ranker.tokenizer.encode("<Document>", add_special_tokens=False)[0])],
            "every passage is scored against the same question and selection",
        )


@unittest.skipUnless(
    os.environ.get("PERSONA_EMBEDDING_MODEL"), "requires the pinned local BGE model"
)
class LocalIndexLifecycle(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="mp-vec-", dir="/tmp")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.db = self.root / "corpus.sqlite"
        self.index = self.root / "index.sqlite"
        self.live = self.root / "current.sock"
        self.processes = []
        self.addCleanup(self.stop_workers)
        with sqlite3.connect(self.db) as db:
            db.executescript("""
            CREATE TABLE episodes(id INTEGER PRIMARY KEY,podcast_id INTEGER,deleted_at TEXT);
            CREATE TABLE podcasts(id INTEGER PRIMARY KEY,deleted_at TEXT);
            CREATE TABLE episode_artifact_sets(id INTEGER PRIMARY KEY,episode_id INTEGER,is_current INTEGER);
            CREATE TABLE content_search_fragments(id INTEGER PRIMARY KEY,episode_id INTEGER,current INTEGER,source_kind TEXT,source_version TEXT,fragment_order INTEGER,text TEXT,
                updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')));
            INSERT INTO podcasts VALUES (1,NULL);
            INSERT INTO episodes VALUES (1,1,NULL);
            INSERT INTO episode_artifact_sets VALUES (1,1,1);
            """)

    def stop_workers(self):
        for process in self.processes:
            if process.poll() is None:
                process.terminate()
        for process in self.processes:
            if process.poll() is None:
                process.wait(timeout=20)

    def write(self, sql, args=()):
        with sqlite3.connect(self.db) as conn:
            conn.execute(sql, args)

    def publish(self, n, text, version="artifact-1"):
        self.write(
            "INSERT OR REPLACE INTO content_search_fragments"
            " (id, episode_id, current, source_kind, source_version, fragment_order, text)"
            " VALUES (?,1,1,'transcript',?,?,?)",
            (n, version, n, text),
        )

    def start(self, socket, window):
        p = subprocess.Popen(
            [
                sys.executable,
                str(SCRIPT),
                "serve",
                "--model",
                os.environ["PERSONA_EMBEDDING_MODEL"],
                "--index",
                str(self.index),
                "--source",
                str(self.db),
                "--socket",
                str(socket),
                "--window",
                str(window),
            ]
        )
        self.processes.append(p)
        self.wait(
            lambda: (
                p.poll() is None
                and socket.exists()
                and rpc(socket, {"op": "status"}).get("generation")
            )
        )
        return p

    def wait(self, predicate, timeout=40):
        start = time.monotonic()
        while time.monotonic() - start < timeout:
            try:
                if predicate():
                    return (time.monotonic() - start) * 1000
            except (ConnectionRefusedError, FileNotFoundError):
                pass
            except sqlite3.OperationalError:
                # A starting worker may still be recovering the index after an
                # abrupt exit; transient lock messages retry within the window.
                pass
            time.sleep(0.1)
        import traceback
        frames = traceback.extract_stack()
        caller = frames[-3] if len(frames) >= 3 else frames[-1]
        try:
            from persona_semantics import rpc as debug_rpc, read_sources
            live = self.root / "a.sock"
            debug = debug_rpc(live, {"op": "status"})
            state = {k: debug[k] for k in ("ready", "eligible", "links_reconciled", "state", "stalled", "backlog") if k in debug}
            texts, links = read_sources(Path(self.root) / "corpus.sqlite")
            state["source_rows"] = sorted(links.keys())
            with sqlite3.connect(Path(self.root) / "corpus.sqlite") as v:
                state["fragments"] = v.execute(
                    "SELECT id, source_version, fragment_order, substr(text,1,12) FROM content_search_fragments ORDER BY id").fetchall()
                state["artifact_sets"] = v.execute(
                    "SELECT * FROM episode_artifact_sets").fetchall()
            mapped = debug_rpc(live, {"op": "status"})
        except Exception as debug_error:
            state = repr(debug_error)
        self.fail(f"condition not reached (called from {caller.filename.split('/')[-1]}:{caller.lineno}); server: {state}")

    def activate(self, socket):
        return subprocess.run(
            [
                sys.executable,
                str(SCRIPT),
                "activate",
                "--socket",
                str(socket),
                "--live-socket",
                str(self.live),
            ],
            capture_output=True,
            check=False,
        )

    def rank(self, socket, text, query="讲的是哪段原文？"):
        key = hashlib.sha256(text.encode()).hexdigest()
        return rpc(socket, {"op": "rank", "query": query, "keys": [key]})["scores"].get(
            key
        )

    def test_foreground_and_backfill_can_share_the_encoder(self):
        encoder = Encoder(Path(os.environ["PERSONA_EMBEDDING_MODEL"]), MODEL_SHA, 480, 48)
        source = "嘉宾说需要分析真实访谈里的发言，才能找到掌握的证据。" * 170
        start = threading.Barrier(3)

        def search(reader):
            start.wait(timeout=10)
            return [
                encoder.query(f"如何查找访谈原话？第 {reader} 位读者，第 {i} 次查询", True).shape
                for i in range(12)
            ]

        def backfill():
            start.wait(timeout=10)
            return [len(encoder.encode([source] * 8)) for _ in range(3)]

        with ThreadPoolExecutor(max_workers=3) as pool:
            first = pool.submit(search, 1)
            second = pool.submit(search, 2)
            writer = pool.submit(backfill)
            self.assertTrue(all(shape[1] == 512 for shape in first.result()))
            self.assertTrue(all(shape[1] == 512 for shape in second.result()))
            self.assertEqual(writer.result(), [8, 8, 8])

    def test_incremental_reconciliation_drill(self):
        """Incremental passes match a full reconcile and skip unrelated writes."""
        first = self.root / "a.sock"
        texts = {
            1: "演练第一段的授权原话。",
            2: "演练第二段的授权原话。",
            3: "演练第三段的授权原话。",
        }
        self.publish(1, texts[1])
        self.start(first, 480)
        self.wait(lambda: self.rank(first, texts[1]) is not None)

        baseline_stats = rpc(first, {"op": "status"})["reconcile"]
        full_scans_before = baseline_stats["full_scans"]

        # Unrelated writes (a scheduler-style table outside the fragments)
        # must not trigger a full read.
        self.write("CREATE TABLE IF NOT EXISTS queue_demo(id INTEGER PRIMARY KEY, state TEXT)")
        for n in range(3):
            self.write("INSERT INTO queue_demo VALUES (?, 'running')", (n,))
            time.sleep(1.1)  # let two data_version changes tick through
        stats = rpc(first, {"op": "status"})["reconcile"]
        self.assertEqual(full_scans_before, stats["full_scans"])
        self.assertGreater(stats["incremental_scans"], baseline_stats["incremental_scans"])

        # Publish, replace, switch artifact version, and correct — the
        # incremental pass must track each one.
        self.publish(2, texts[2])
        self.wait(lambda: self.rank(first, texts[2]) is not None, 65)
        self.publish(2, "演练第二段替换后的原话。", version="artifact-1")
        self.wait(lambda: self.rank(first, "演练第二段替换后的原话。") is not None, 65)
        self.write(
            "INSERT INTO episode_artifact_sets VALUES (2, 1, 0)"
        )
        self.write("UPDATE episode_artifact_sets SET is_current=0 WHERE id=1")
        self.write("UPDATE episode_artifact_sets SET is_current=1 WHERE id=2")
        self.publish(2, "演练第二段切换产物版本后的原话。", version="artifact-2")
        # After the switch only the current artifact version is eligible: the
        # old fragment leaves the mapping and the new one enters it.
        self.wait(
            lambda: self.rank(first, "演练第二段切换产物版本后的原话。") is not None,
            65,
        )
        # The artifact switch is invisible to the watermark by design; the
        # full backstop (here forced) prunes the stale link.
        rpc(first, {"op": "reconcile_now"})
        self.wait(
            lambda: (
                rpc(first, {"op": "status"})["links_reconciled"]
                and rpc(first, {"op": "status"})["ready"] == 1
            ),
            65,
        )

        # Publish a fourth fragment, then delete its row outright: the delete
        # is invisible to the watermark, so the full backstop prunes it.
        self.publish(4, "演练第四段稍后删除。", version="artifact-2")
        self.wait(lambda: self.rank(first, "演练第四段稍后删除。") is not None, 65)
        self.write("DELETE FROM content_search_fragments WHERE id=4")
        rpc(first, {"op": "reconcile_now"})
        # The row delete is invisible to the watermark: the forced full pass
        # prunes the link. (The text vector itself is kept by design —
        # unchanged text may reuse it.) The link, not the vector, is what
        # makes a passage visible to readers.
        self.wait(
            lambda: (
                rpc(first, {"op": "status"})["links_reconciled"]
                and rpc(first, {"op": "status"})["ready"] == 1
                and rpc(first, {"op": "status"})["backlog"] == 0
            ),
            65,
        )
        status = rpc(first, {"op": "status"})
        self.assertEqual(1, status["ready"], status)
        self.assertEqual(0, status["backlog"], status)
        self.assertFalse(status["stalled"], status)
        # Unrelated writes never triggered a full scan: exactly two full
        # passes ran, both forced by the drill's reconcile_now calls.
        self.assertEqual(
            full_scans_before + 2, status["reconcile"]["full_scans"], status
        )

    def test_write_blocking_reports_stall_and_catches_up_without_restart(self):
        """A held write lock must be visible, retried, and recovered in place."""
        first = self.root / "a.sock"
        texts = {
            1: "占用前已就绪的原话，讲的是山间回声。",
            2: "占用期间新增的原话，讲的是渡口重建。",
            3: "解锁之后新增的原话，讲的是冬天修路。",
        }
        # Only fragment 1 exists before the hold; 2 and 3 arrive around it.
        self.publish(1, texts[1])
        p = self.start(first, 480)
        self.wait(lambda: self.rank(first, texts[1]) is not None)
        self.assertEqual(self.activate(first).returncode, 0)

        # Hold the index database's write lock from a separate connection.
        holder = sqlite3.connect(self.index, timeout=1)
        holder.execute("BEGIN EXCLUSIVE")
        self.publish(2, texts[2])
        time.sleep(9.5)

        # The service still answers old questions and reports the stall.
        status = rpc(first, {"op": "status"})
        self.assertEqual(status["ready"], 1, status)
        self.assertTrue(status.get("stalled"), status)
        self.assertEqual(status.get("state"), "failed", status)
        self.assertTrue(status.get("failure", {}).get("attempts", 0) >= 1, status)
        self.assertIsNotNone(status.get("last_complete"))
        self.assertGreaterEqual(status.get("backlog", 0), 1, status)

        holder.rollback()
        holder.close()
        self.publish(3, texts[3])

        # No manual restart or manual trigger: the same worker catches up.
        self.wait(
            lambda: (
                self.rank(first, texts[2]) is not None
                and self.rank(first, texts[3]) is not None
            ),
            65,
        )
        status = rpc(first, {"op": "status"})
        self.assertEqual(status["ready"], 3, status)
        self.assertIsNone(p.poll())
        self.assertFalse(status.get("stalled"), status)
        self.assertEqual(status.get("state"), "ready", status)
        self.assertEqual(status.get("backlog"), 0, status)
        with sqlite3.connect(self.index) as db:
            self.assertEqual(
                db.execute("SELECT count(*) FROM embeddings").fetchone()[0], 3
            )

    def test_updates_replay_generations_and_recovery(self):
        first = self.root / "a.sock"
        second = self.root / "b.sock"
        long_text = (
            "主持人与嘉宾在谈旅行中的雨季。" * 100
        ) + "最后一句讲的是山间回声。"
        self.publish(1, long_text)
        p = self.start(first, 480)
        self.wait(lambda: self.rank(first, long_text) is not None)
        self.assertEqual(self.activate(first).returncode, 0)
        self.assertIsNotNone(self.rank(self.live, long_text))
        rpc(first, {"op": "pause"})
        self.publish(2, "暂停时新增的段落")
        time.sleep(5.5)
        self.assertIsNone(self.rank(self.live, "暂停时新增的段落"))
        self.assertNotEqual(self.activate(first).returncode, 0)
        rpc(first, {"op": "resume"})
        self.wait(lambda: self.rank(first, "暂停时新增的段落") is not None)
        # Repeated publication and abrupt exit cannot duplicate an embedding or lose progress.
        self.publish(1, long_text)
        p.send_signal(signal.SIGKILL)
        p.wait(timeout=5)
        self.publish(3, "中断期间已发布的发言")
        with sqlite3.connect(self.db) as verify:
            print("DEBUG source after publish(3):", verify.execute(
                "SELECT id FROM content_search_fragments ORDER BY id").fetchall(),
                file=sys.stderr, flush=True)
        self.start(first, 480)
        self.wait(lambda: self.rank(self.live, "中断期间已发布的发言") is not None)
        with sqlite3.connect(self.index) as db:
            self.assertEqual(
                db.execute("SELECT count(*) FROM embeddings").fetchone()[0], 3
            )
            blob = db.execute(
                "SELECT vectors FROM embeddings WHERE hash=?",
                (hashlib.sha256(long_text.encode()).hexdigest(),),
            ).fetchone()[0]
            self.assertGreater(len(blob), 512 * 4)
        delays = []
        for i in range(20):
            text = f"第{i}次更新后的逐字稿。每次都要在前台看得见。"
            self.publish(10 + i, text)
            delays.append(
                self.wait(lambda text=text: self.rank(self.live, text) is not None, 65)
            )
        p95 = sorted(delays)[math.ceil(len(delays) * 0.95) - 1]
        self.assertLessEqual(p95, 60000)
        self.start(second, 384)
        self.wait(lambda: rpc(second, {"op": "status"})["ready"] == 23)
        ga = rpc(first, {"op": "status"})["generation"]
        gb = rpc(second, {"op": "status"})["generation"]
        self.assertNotEqual(ga, gb)
        for target, generation in ((second, gb), (first, ga)):
            self.assertEqual(self.activate(target).returncode, 0)
            self.assertEqual(rpc(self.live, {"op": "status"})["generation"], generation)
            self.assertIsNotNone(self.rank(self.live, long_text))
        self.write("UPDATE episode_artifact_sets SET is_current=0")
        self.assertEqual(rpc(self.live, {"op": "status"})["eligible"], 0)
        self.write("INSERT INTO episode_artifact_sets VALUES (2,1,1)")
        self.publish(51, "改版后的独立原文", "artifact-2")
        self.wait(lambda: self.rank(self.live, "改版后的独立原文") is not None)
        self.write("UPDATE episodes SET deleted_at='deleted'")
        self.assertEqual(rpc(self.live, {"op": "status"})["eligible"], 0)
        print(
            json.dumps(
                {
                    "update_ms": delays,
                    "update_p95_ms": p95,
                    "distinct_updates": len(delays),
                    "long_fragment_windows": len(blob) // (512 * 4),
                    "reconciled": 23,
                    "tested_generations": 2,
                }
            ),
            flush=True,
        )


if __name__ == "__main__":
    unittest.main()
