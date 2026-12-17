#!/usr/bin/env python3
"""Offline transcript embeddings for contentsearch. All communication uses a private Unix socket."""

import argparse
import contextlib
import functools
import hashlib
import json
import os
import re
import resource
import select
import signal
import socket
import socketserver
import sqlite3
import sys
import threading
import time
import traceback
from pathlib import Path

from persona_reranker import comparison_facets
from persona_comparison import RPCCodedError, comparison_sources

MODEL_SHA = "354763b9b1357bc9c44f62c6be2276321081ed2567773608c0d0785b61d5a026"
# Local RPC request cap; an over-limit line is classified by size before any
# JSON parsing so oversized requests get their own error code.
CLASSIFY_LIMIT = 10 << 20
# Incremental reconciliation only reads fragments changed since the watermark;
# a full pass runs at startup and at this interval as the backstop for
# deletions, soft deletes and artifact-set switches.
FULL_RECONCILE_INTERVAL = 600.0
INCREMENTAL_BATCH = 400
# The stored watermark never moves closer than this to the current time.
# Writers stamp updated_at before their transaction commits (the backend's
# SQLite busy timeout is 5 s), and many rows share one stamp; rows that are
# this recent may still be committing, so they are re-read until they are
# certainly visible. Older rows are never re-read by unrelated writes.
WATERMARK_LOOKBACK_SECONDS = 10.0
PREFIX = "为这个句子生成表示以用于检索相关文章："
CURRENT_FROM = """
FROM content_search_fragments f
JOIN episodes e ON e.id=f.episode_id AND e.deleted_at IS NULL
JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL
WHERE f.current=1 AND f.source_kind='transcript' AND f.text<>''
AND (EXISTS (SELECT 1 FROM episode_artifact_sets a WHERE a.episode_id=e.id
             AND a.is_current=1 AND f.source_version='artifact-'||a.id)
 OR (f.source_version NOT LIKE 'artifact-%' AND NOT EXISTS
      (SELECT 1 FROM episode_artifact_sets a WHERE a.episode_id=e.id)))
"""


def digest(text):
    return hashlib.sha256(text.encode()).hexdigest()


def read_sources(source):
    with contextlib.closing(
        sqlite3.connect(source.as_uri() + "?mode=ro", uri=True, timeout=1)
    ) as db:
        texts = {}
        links = {}
        query = (
            "SELECT f.id, f.episode_id, f.source_kind, f.source_version, f.fragment_order, f.text "
            + CURRENT_FROM
            + " ORDER BY f.id"
        )
        for row_id, episode, kind, version, order, text in db.execute(query):
            key = digest(text)
            texts[key] = (row_id, text)
            links[(episode, kind, version, order)] = key
        return texts, links


@contextlib.contextmanager
def index(path):
    with contextlib.closing(sqlite3.connect(path, timeout=3)) as db, db:
        yield db


class Encoder:
    def __init__(self, model_path, weights_sha, window, stride):
        os.environ["HF_HUB_OFFLINE"] = "1"
        os.environ["TRANSFORMERS_OFFLINE"] = "1"
        os.environ["TOKENIZERS_PARALLELISM"] = "false"
        import numpy as np
        import torch
        from transformers import AutoModel, AutoTokenizer

        with (model_path / "model.safetensors").open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != weights_sha:
                raise ValueError("model weights do not match the pinned SHA-256")
        if not 32 <= window <= 512 or not 0 <= stride < window - 2:
            raise ValueError("invalid passage window or overlap")
        torch.set_num_threads(2)
        self.torch, self.np = torch, np
        self.tokenizer = AutoTokenizer.from_pretrained(
            model_path, local_files_only=True
        )
        self.model = AutoModel.from_pretrained(
            model_path, local_files_only=True, use_safetensors=True
        ).eval()
        if self.model.config.hidden_size != 512:
            raise ValueError("expected a 512-dimensional BGE encoder")
        files = [
            "config.json",
            "tokenizer.json",
            "tokenizer_config.json",
            "special_tokens_map.json",
            "vocab.txt",
        ]
        signatures = [
            hashlib.sha256((model_path / f).read_bytes()).hexdigest() for f in files
        ]
        self.generation = digest(
            json.dumps(
                [weights_sha, signatures, window, stride, PREFIX, "cls-l2-f32-v1"]
            )
        )
        self.window, self.stride = window, stride
        self.lock = threading.Lock()
        self.tokenizer_lock = threading.Lock()
        self.waiting = threading.Event()
        self.query = functools.lru_cache(maxsize=64)(self._encode_query)

    def encode(self, texts, query=False):
        texts = [PREFIX + text for text in texts] if query else texts
        # The fast tokenizer temporarily changes its padding and truncation
        # settings. Foreground queries and backfill must not call it together.
        with self.tokenizer_lock:
            inputs = self.tokenizer(
                texts,
                padding=True,
                truncation=True,
                max_length=self.window,
                stride=0 if query else self.stride,
                return_overflowing_tokens=not query,
                return_tensors="pt",
            )
        owners = inputs.pop("overflow_to_sample_mapping", None)
        batches = []
        for start in range(0, len(inputs["input_ids"]), 8):
            if not query:
                while self.waiting.is_set():
                    time.sleep(0.005)
            with self.lock, self.torch.inference_mode():
                batch = {k: v[start : start + 8] for k, v in inputs.items()}
                cls = self.model(**batch).last_hidden_state[:, 0, :]
                batches.append(
                    self.torch.nn.functional.normalize(cls, dim=1).numpy().astype("<f4")
                )
        vectors = self.np.concatenate(batches)
        if query:
            return vectors
        return [vectors[owners.numpy() == i].tobytes() for i in range(len(texts))]

    def _encode_query(self, text, compare=False, facet_text=None):
        self.waiting.set()
        try:
            # Treat distinct parts of a multi-clause question as additional search
            # views. Only the original full query carries the majority weight.
            clauses = [
                s.strip()
                for s in re.split(r"[。？！?!；;，,\n]", text)
                if len(s.strip()) >= 6
            ]
            if compare:
                # Comparison facets come from the question alone (#587): a
                # reader's selection merged into the recall text must not
                # replace the two sides being compared.
                clauses = comparison_facets(facet_text or text) or clauses
            views = [text] + [s for s in dict.fromkeys(clauses) if s != text][:4]
            return self.encode(views, query=True)
        finally:
            self.waiting.clear()


def comparison_passage_texts(index, locators):
    """Resolve authorized locators against the read-only library.

    Criteria match read_sources exactly (current fragments of visible
    episodes under the current artifact set). A locator that no longer
    resolves stays in place with empty text and fails the comparison closed
    instead of silently ranking a different passage.
    """
    texts = []
    with contextlib.closing(
        sqlite3.connect(index.source.as_uri() + "?mode=ro", uri=True, timeout=3)
    ) as db:
        for entry in locators:
            row = db.execute(
                "SELECT f.text "
                + CURRENT_FROM
                + " AND f.episode_id=? AND f.source_version=? AND f.fragment_order=?",
                (entry["episode"], entry["source_version"], entry["fragment_order"]),
            ).fetchone()
            texts.append({"episode": entry["episode"], "title": entry.get("title", ""), "text": row[0] if row else ""})
    return texts


class TranscriptIndex:
    def __init__(self, args):
        self.source, self.path = args.source.resolve(), args.index.resolve()
        self.encoder = Encoder(args.model, args.weights_sha, args.window, args.stride)
        self.generation = self.encoder.generation
        self.lexicon = None
        if args.dictionary:
            from persona_dictionary import BilingualDictionary

            self.lexicon = BilingualDictionary(args.dictionary)
        self.reranker = None
        if args.reranker:
            from persona_reranker import PassageReranker

            self.reranker = PassageReranker(
                args.reranker, self.encoder.torch, args.shortlist_reranker
            )
        self.stopping = threading.Event()
        self.wakeup = threading.Event()
        self.started_at = time.time()
        self.rank_requests = 0
        self.encode_seconds = 0.0
        self.encoded_texts = 0
        # Faults stay visible in memory even when recording them into the
        # index database fails for the same reason as the original error.
        self.failure = None
        self.reconcile_stats = {
            "full_scans": 0,
            "incremental_scans": 0,
            "incremental_rows": 0,
        }
        self.force_full = False
        self.stage = "starting"
        with index(self.path) as db:
            db.execute("PRAGMA journal_mode=WAL")
            db.execute(
                "CREATE TABLE IF NOT EXISTS reconcile_state(id INTEGER PRIMARY KEY CHECK(id=1), text_watermark TEXT NOT NULL DEFAULT '', row_watermark INTEGER NOT NULL DEFAULT 0)"
            )
            db.execute(
                "INSERT OR IGNORE INTO reconcile_state(id) VALUES (1)"
            )
            db.execute(
                "CREATE TABLE IF NOT EXISTS source_fragments(episode_id INTEGER,kind TEXT,version TEXT,fragment_order INTEGER,hash TEXT NOT NULL,PRIMARY KEY(episode_id,kind,version,fragment_order)) WITHOUT ROWID"
            )
            db.execute(
                "CREATE TABLE IF NOT EXISTS embeddings(generation TEXT, hash TEXT, vectors BLOB NOT NULL, PRIMARY KEY(generation,hash)) WITHOUT ROWID"
            )
            db.execute(
                "CREATE TABLE IF NOT EXISTS generations(id TEXT PRIMARY KEY, paused INTEGER NOT NULL DEFAULT 0, last_complete REAL, error TEXT)"
            )
            db.execute(
                "INSERT OR IGNORE INTO generations(id) VALUES (?)", (self.generation,)
            )

    def record_failure(self, exc):
        """Remember the fault in memory, then try to persist it once."""
        failure = self.failure or {
            "error": type(exc).__name__,
            "detail": str(exc),
            "since": time.time(),
            "attempts": 0,
            "recorded": False,
        }
        failure["attempts"] += 1
        failure["error"] = type(exc).__name__
        failure["detail"] = str(exc)
        self.failure = failure
        if failure["recorded"]:
            return
        try:
            with index(self.path) as db:
                db.execute(
                    "UPDATE generations SET error=? WHERE id=?",
                    (failure["error"], self.generation),
                )
            failure["recorded"] = True
        except (OSError, sqlite3.Error):
            # The write failed for the same reason as the original fault; the
            # in-memory record above still reports it through status.
            pass

    def clear_failure(self):
        self.failure = None
        try:
            with index(self.path) as db:
                db.execute(
                    "UPDATE generations SET last_complete=?,error=NULL WHERE id=?",
                    (time.time(), self.generation),
                )
        except (OSError, sqlite3.Error):
            pass

    def retry_delay(self, attempts):
        """Controlled backoff: no busy spinning, recovery still within budget."""
        # 2 * 1.5**5 already exceeds the cap; bounding the exponent keeps a
        # long outage from overflowing the float and ending the worker.
        return min(15.0, 2.0 * (1.5 ** min(max(attempts - 1, 0), 6)))

    def reconcile_links(self):
        # Serialize observations across rebuilding workers. Never let an older
        # read overwrite a newer version already recorded by another process.
        with index(self.path) as db:
            db.execute("BEGIN IMMEDIATE")
            texts, links = read_sources(self.source)
            previous = {
                tuple(row[:4]): row[4]
                for row in db.execute(
                    "SELECT episode_id,kind,version,fragment_order,hash FROM source_fragments"
                )
            }
            db.executemany(
                "DELETE FROM source_fragments WHERE episode_id=? AND kind=? AND version=? AND fragment_order=?",
                previous.keys() - links.keys(),
            )
            db.executemany(
                "INSERT INTO source_fragments VALUES (?,?,?,?,?) ON CONFLICT(episode_id,kind,version,fragment_order) DO UPDATE SET hash=excluded.hash",
                [(*pos, key) for pos, key in links.items() if previous.get(pos) != key],
            )
            return texts

    def materialized(self):
        with index(self.path) as db:
            return {
                r[0]
                for r in db.execute(
                    "SELECT hash FROM embeddings WHERE generation=?", (self.generation,)
                )
            }

    def incremental_reconcile(self, cursor=None):
        """Reconcile only fragments changed since the watermark.

        Reads locators of changed rows first (no utterance text), then fetches
        text for just those rows under the same eligibility as a full pass.
        Rows that changed but no longer qualify (deleted episode, artifact
        switch) have their link pruned here; rows deleted without a trace are
        caught by the periodic full pass. The watermark advances in the same
        transaction as the link updates.
        """
        with index(self.path) as db:
            db.execute("BEGIN IMMEDIATE")
            watermark = db.execute(
                "SELECT text_watermark,row_watermark FROM reconcile_state WHERE id=1"
            ).fetchone() or ("", 0)
            changed = []
            texts, links = {}, {}
            # An empty watermark (fresh state, or a failed full-pass refresh)
            # must reconcile everything: NULL cannot be compared, so the
            # filter is dropped rather than silently matching no rows.
            # Compare at full precision (datetime() truncates to the second).
            # The first batch starts after the stored watermark, which is held
            # behind recent commits (store_watermark); follow-up batches of the
            # same pass continue strictly after the previous batch, so a pass
            # always moves forward and ends.
            if cursor is not None:
                changed_filter = "WHERE (julianday(f.updated_at), f.id) > (julianday(?), ?) "
                parameters = [cursor[0], cursor[1]]
            elif watermark[0] == "":
                changed_filter, parameters = "", []
            else:
                changed_filter = "WHERE julianday(f.updated_at) > julianday(?) "
                parameters = [watermark[0]]
            parameters.append(INCREMENTAL_BATCH)
            with contextlib.closing(
                sqlite3.connect(self.source.as_uri() + "?mode=ro", uri=True, timeout=3)
            ) as source:
                for row_id, episode, kind, version, order, ts in source.execute(
                    "SELECT f.id, f.episode_id, f.source_kind, f.source_version, f.fragment_order, f.updated_at "
                    "FROM content_search_fragments f "
                    + changed_filter
                    + "ORDER BY julianday(f.updated_at), f.id LIMIT ?",
                    parameters,
                ):
                    changed.append((row_id, episode, kind, version, order, ts))
                row_ids = [row[0] for row in changed]
                if row_ids:
                    for row_id, episode, kind, version, order, text in source.execute(
                        "SELECT f.id, f.episode_id, f.source_kind, f.source_version, f.fragment_order, f.text "
                        + CURRENT_FROM
                        + " AND f.id IN (SELECT value FROM json_each(?))",
                        (json.dumps(row_ids),),
                    ):
                        key = hashlib.sha256(text.encode()).hexdigest()
                        texts[key] = (row_id, text)
                        links[(episode, kind, version, order)] = key
            for entry in changed:
                position = (entry[1], entry[2], entry[3], entry[4])
                stored = db.execute(
                    "SELECT hash FROM source_fragments WHERE episode_id=? AND kind=? AND version=? AND fragment_order=?",
                    position,
                ).fetchone()
                if stored is not None and links.get(position) != stored[0]:
                    db.execute(
                        "DELETE FROM source_fragments WHERE episode_id=? AND kind=? AND version=? AND fragment_order=?",
                        position,
                    )
            db.executemany(
                "INSERT INTO source_fragments VALUES (?,?,?,?,?) ON CONFLICT(episode_id,kind,version,fragment_order) DO UPDATE SET hash=excluded.hash",
                [(*position, key) for position, key in links.items()],
            )
            # The watermark is returned, not stored: the caller advances it
            # only after this batch of texts has actually been encoded, so a
            # paused or interrupted batch is re-read instead of being lost.
            self.reconcile_stats["incremental_rows"] += len(links)
            pending = (changed[-1][5], changed[-1][0]) if changed else None
            # A full batch means more changed rows may follow: the caller reads
            # the next batch at once instead of waiting for another write.
            return texts, pending, len(changed) >= INCREMENTAL_BATCH

    def source_watermark(self):
        """The newest fragment stamp, read before a full pass starts.

        Taking it first means rows written during the pass stay ahead of the
        watermark and are read by the next incremental pass. An empty library
        yields an empty watermark, which simply keeps reconciling everything.
        """
        with contextlib.closing(
            sqlite3.connect(self.source.as_uri() + "?mode=ro", uri=True, timeout=3)
        ) as source:
            row = source.execute(
                "SELECT max(updated_at), max(id) FROM content_search_fragments"
            ).fetchone()
        return (row[0] or "", row[1] or 0) if row else ("", 0)

    def store_watermark(self, watermark):
        """Persist the watermark, held at least the look-back window behind now.

        Rows stamped within the window may still be committing, so the next
        pass re-reads them; once they are older, the watermark moves past them
        and unrelated writes never read their text again. An unparseable stamp
        resets to an empty watermark, which reconciles everything.
        """
        stamp, row = watermark
        window = WATERMARK_LOOKBACK_SECONDS / 86400.0
        with index(self.path) as db:
            if stamp:
                invalid, recent, cap = db.execute(
                    "SELECT julianday(?) IS NULL, julianday(?) > julianday('now') - ?, "
                    "strftime('%Y-%m-%d %H:%M:%f+00:00', julianday('now') - ?)",
                    (stamp, stamp, window, window),
                ).fetchone()
                if invalid:
                    stamp, row = "", 0
                elif recent:
                    stamp, row = cap, 0
            db.execute(
                "UPDATE reconcile_state SET text_watermark=?,row_watermark=? WHERE id=1",
                (stamp, row),
            )

    def trigger_full_reconcile(self):
        """Explicitly schedule one full pass (ops hook and missed-event backstop)."""
        self.wakeup.set()

    def reconcile(self):
        # data_version is only meaningful across reads on the same connection.
        # An idle library does not need its transcripts re-read every five seconds.
        try:
            while not self.stopping.is_set():
                try:
                    with contextlib.closing(
                        sqlite3.connect(self.source.as_uri() + "?mode=ro", uri=True)
                    ) as monitor:
                        self.follow_source(monitor)
                except Exception as exc:
                    # Losing the monitor connection must not end the worker:
                    # reopen it after the same controlled backoff.
                    self.record_failure(exc)
                    self.stopping.wait(self.retry_delay(self.failure["attempts"]))
        finally:
            # A worker that ends while the service keeps serving can never
            # clear its own fault, so status reports the stall from then on.
            if not self.stopping.is_set():
                failure = self.failure or {
                    "error": "WorkerExited",
                    "since": time.time(),
                    "attempts": 0,
                    "recorded": False,
                }
                failure["worker_exited"] = True
                self.failure = failure

    def follow_source(self, monitor):
        completed_version = None
        retry_at = 0.0
        last_full = 0.0
        # Incremental passes cannot see deletes or artifact switches. Once any
        # change has gone through them, a full pass is owed within the
        # interval, even if the library falls idle right after.
        changed_since_full = False
        cursor = None
        while not self.stopping.is_set():
            self.wakeup.clear()
            try:
                # A failing round backs off before retrying; earlier wakeups
                # (pause/resume/foreground rank pressure) still cut the wait.
                if self.failure:
                    remaining = retry_at - time.monotonic()
                    if remaining > 0:
                        self.wakeup.wait(min(2.0, remaining))
                        continue
                version = monitor.execute("PRAGMA data_version").fetchone()[0]
                force = self.force_full
                full_due = time.monotonic() - last_full >= FULL_RECONCILE_INTERVAL
                if not force and version == completed_version and not (
                    changed_since_full and full_due
                ):
                    self.wakeup.wait(2)
                    continue
                pending_watermark = None
                if force or last_full == 0 or full_due:
                    # Startup and the periodic backstop: full reconciliation
                    # catches deletions, soft deletes, artifact switches and
                    # any other event the watermark cannot see.
                    self.stage = "full"
                    more, cursor = False, None
                    pending_watermark = self.source_watermark()
                    rows = self.reconcile_links()
                    self.force_full = False
                    self.reconcile_stats["full_scans"] += 1
                else:
                    self.stage = "incremental"
                    rows, pending_watermark, more = self.incremental_reconcile(cursor)
                    self.reconcile_stats["incremental_scans"] += 1
                missing = sorted(rows.keys() - self.materialized())
                for start in range(0, len(missing), 8):
                    if self.stopping.is_set():
                        return
                    with index(self.path) as db:
                        (paused,) = db.execute(
                            "SELECT paused FROM generations WHERE id=?",
                            (self.generation,),
                        ).fetchone()
                    if paused:
                        break
                    batch = missing[start : start + 8]
                    started = time.monotonic()
                    vectors = self.encoder.encode([rows[key][1] for key in batch])
                    self.encode_seconds += time.monotonic() - started
                    self.encoded_texts += len(batch)
                    # Re-read the originating row after encoding. A concurrent
                    # source replacement must never publish an obsolete job.
                    row_ids = [rows[key][0] for key in batch]
                    with contextlib.closing(
                        sqlite3.connect(self.source.as_uri() + "?mode=ro", uri=True)
                    ) as source:
                        live = dict(
                            source.execute(
                                "SELECT f.id, f.text "
                                + CURRENT_FROM
                                + " AND f.id IN (SELECT value FROM json_each(?))",
                                (json.dumps(row_ids),),
                            )
                        )

                    # Hashes address immutable text. A stale in-flight write cannot
                    # be returned unless the caller authorizes the same text again.
                    with index(self.path) as db:
                        db.executemany(
                            "INSERT OR IGNORE INTO embeddings VALUES (?,?,?)",
                            [
                                (self.generation, k, v)
                                for k, v in zip(batch, vectors, strict=True)
                                if live.get(rows[k][0]) == rows[k][1]
                            ],
                        )
                    self.stopping.wait(0.015)
                else:
                    if self.stage == "full":
                        last_full = time.monotonic()
                        changed_since_full = False
                    else:
                        changed_since_full = True
                    # The watermark advances only now: everything this pass
                    # saw has been embedded, so nothing is ever skipped.
                    if pending_watermark:
                        self.store_watermark(pending_watermark)
                    if more:
                        # A capped batch: read the rest now, not on the next write.
                        cursor = pending_watermark
                        continue
                    cursor = None
                    completed_version = version
                    self.clear_failure()
            except Exception as exc:
                # Any fault, not only storage errors, backs off and retries in
                # place; an escaped exception would end the worker silently.
                cursor = None
                traceback.print_exc(file=sys.stderr)
                sys.stderr.flush()
                self.record_failure(exc)
                retry_at = time.monotonic() + self.retry_delay(
                    self.failure["attempts"]
                )
                print(
                    "index reconcile failed:",
                    self.stage,
                    type(exc).__name__,
                    str(exc),
                    "attempt",
                    self.failure["attempts"],
                    "recorded",
                    self.failure["recorded"],
                    "retry_in_s",
                    round(retry_at - time.monotonic(), 1) if self.failure else None,
                    "now",
                    round(time.time() % 1000, 1),
                    file=sys.stderr,
                    flush=True,
                )
            self.wakeup.wait(2)

    def handle(self, request, connected=lambda: True, preview=None):
        op = request.get("op")
        if op == "runtime":
            return {
                "generation": self.generation,
                "process_started_at": self.started_at,
                "rank_requests": self.rank_requests,
                "encoded_texts_since_start": self.encoded_texts,
                "reranker": self.reranker is not None,
            }
        if op == "comparison_sources":
            if not isinstance(request.get("passages"), list) or not isinstance(request.get("sides"), list):
                raise RPCCodedError("invalid_request")
            request["passages"] = comparison_passage_texts(self, request["passages"])
            return comparison_sources(self, index, request, connected)
        if op == "rerank":
            if not self.reranker:
                raise RuntimeError("reranker offline")
            return self.reranker.rank(request, connected, preview)
        if op == "reconcile_now":
            # Missed-event backstop: force the next pass to be a full one,
            # catching deletes and switches the watermark cannot see.
            with index(self.path) as db:
                db.execute(
                    "UPDATE reconcile_state SET text_watermark='',row_watermark=0 WHERE id=1"
                )
            self.force_full = True
            self.wakeup.set()
            return {"generation": self.generation, "scheduled": True}
        if op in ("pause", "resume"):
            with index(self.path) as db:
                db.execute(
                    "UPDATE generations SET paused=? WHERE id=?",
                    (int(op == "pause"), self.generation),
                )
            self.wakeup.set()
            return {"generation": self.generation, "paused": op == "pause"}
        if op == "status":
            texts, links = read_sources(self.source)
            with index(self.path) as db:
                mapped = {
                    tuple(r[:4]): r[4]
                    for r in db.execute(
                        "SELECT episode_id,kind,version,fragment_order,hash FROM source_fragments"
                    )
                }
                paused, at, error = db.execute(
                    "SELECT paused,last_complete,error FROM generations WHERE id=?",
                    (self.generation,),
                ).fetchone()
            present = self.materialized()
            ready = sum(key in present for key in links.values())
            failure = self.failure
            backlog = len(links) - ready
            # Old results stay served while the update path is blocked; the
            # state distinguishes serving-old-plus-updating from stalled and
            # paused, and carries the reason, the last success and the backlog.
            if paused:
                state = "paused"
            elif failure:
                state = "failed"
            elif backlog > 0 or mapped != links:
                state = "updating"
            else:
                state = "ready"
            return {
                "generation": self.generation,
                "eligible": len(links),
                "links_reconciled": mapped == links,
                "process_started_at": self.started_at,
                "rank_requests": self.rank_requests,
                "ready": ready,
                "state": state,
                "stalled": bool(failure),
                "backlog": backlog,
                "failure": dict(failure) if failure else None,
                "unique_texts": len(texts),
                "process_peak_rss_bytes": resource.getrusage(
                    resource.RUSAGE_SELF
                ).ru_maxrss
                * (1 if sys.platform == "darwin" else 1024),
                "reranker_peak_driver_bytes": self.reranker.peak_driver_bytes
                if self.reranker
                else None,
                "encoded_texts_since_start": self.encoded_texts,
                "encoding_seconds_per_thousand": round(
                    self.encode_seconds * 1000 / self.encoded_texts, 3
                )
                if self.encoded_texts
                else None,
                "index_bytes": sum(
                    path.stat().st_size
                    for path in (
                        self.path,
                        Path(str(self.path) + "-wal"),
                        Path(str(self.path) + "-shm"),
                    )
                    if path.exists()
                ),
                "reranker": self.reranker is not None,
                "shortlist_reranker": bool(self.reranker and self.reranker.shortlist),
                "dictionary_sha256": self.lexicon.sha256 if self.lexicon else None,
                "paused": bool(paused),
                "last_complete": at,
                "error": error,
                "reconcile": dict(self.reconcile_stats),
            }
        if (
            op != "rank"
            or not isinstance(request.get("query"), str)
            or not isinstance(request.get("keys"), list)
        ):
            raise ValueError("invalid request")
        keys = request["keys"]
        if len(keys) > 100000 or not all(
            isinstance(k, str) and len(k) == 64 for k in keys
        ):
            raise ValueError("invalid candidate keys")
        self.rank_requests += 1
        compare = bool(request.get("compare"))
        facet_query = request.get("facet_query") or request["query"]
        if not isinstance(facet_query, str):
            raise ValueError("invalid request")
        query = self.encoder.query(request["query"], compare, facet_query)
        scores = {}
        facets = [{} for _ in range(len(query) - 1)] if compare else []
        with index(self.path) as db:
            for key, blob in db.execute(
                "SELECT hash,vectors FROM embeddings WHERE generation=? AND hash IN (SELECT value FROM json_each(?))",
                (self.generation, json.dumps(keys)),
            ):
                windows = self.encoder.np.frombuffer(blob, dtype="<f4").reshape(-1, 512)
                similarities = (windows @ query.T).max(axis=0)
                for i, facet in enumerate(facets):
                    facet[key] = float(similarities[i + 1])
                scores[key] = float(0.68 * similarities[0] + 0.32 * similarities.max())
        return {
            "generation": self.generation,
            "scores": scores,
            "facet_keys": [sorted(f, key=f.get, reverse=True)[:160] for f in facets],
            "facets": comparison_facets(facet_query) if compare else [],
            "glosses": self.lexicon.lookup(request["query"]) if self.lexicon else {},
            "reranker": self.reranker is not None,
            "shortlist_reranker": bool(self.reranker and self.reranker.shortlist),
        }


def rpc(path, request):
    with socket.socket(socket.AF_UNIX) as channel:
        channel.settimeout(20)
        channel.connect(str(path))
        channel.sendall((json.dumps(request) + "\n").encode())
        result = json.loads(channel.makefile("rb").readline())
        if result.get("error"):
            detail = result.get("detail")
            raise RuntimeError(f"{result['error']}: {detail}" if detail else result["error"])
        return result


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument(
        "command", choices=["serve", "status", "pause", "resume", "activate"]
    )
    cli.add_argument("--socket", type=Path, required=True)
    cli.add_argument("--live-socket", type=Path)
    cli.add_argument("--model", type=Path)
    cli.add_argument("--dictionary", type=Path)
    cli.add_argument("--reranker", type=Path)
    cli.add_argument("--shortlist-reranker", type=Path)
    cli.add_argument("--index", type=Path)
    cli.add_argument("--source", type=Path)
    cli.add_argument("--window", type=int, default=480)
    cli.add_argument("--stride", type=int, default=48)
    cli.add_argument("--weights-sha", default=MODEL_SHA)
    args = cli.parse_args()
    os.umask(0o077)
    if args.command == "activate":
        if (
            not args.live_socket
            or args.socket.absolute() == args.live_socket.absolute()
        ):
            cli.error("activate requires a separate --live-socket symlink")
        status = rpc(args.socket, {"op": "status"})
        if (
            status["eligible"] != status["ready"]
            or not status.get("links_reconciled")
            or status["error"]
            or status["last_complete"] is None
        ):
            raise RuntimeError("new generation is not fully reconciled")
        link = args.live_socket
        if link.exists() and not link.is_symlink():
            raise RuntimeError("refusing to replace a non-symlink")
        tmp = link.with_name(link.name + "." + str(os.getpid()))
        tmp.symlink_to(args.socket.absolute())
        os.replace(tmp, link)
        print(json.dumps(status))
        return
    if args.command != "serve":
        print(json.dumps(rpc(args.socket, {"op": args.command})))
        return
    if (
        not args.source
        or not args.index
        or not args.model
        or args.source.resolve() == args.index.resolve()
    ):
        cli.error("serve requires --source, a separate --index, and --model")
    if args.shortlist_reranker and not args.reranker:
        cli.error("--shortlist-reranker requires --reranker")
    if not args.source.is_file():
        cli.error("source database does not exist")
    if args.socket.is_symlink():
        cli.error("serve on the generation's own socket")
    state = TranscriptIndex(args)

    class Handler(socketserver.StreamRequestHandler):
        def handle(self):
            try:
                self.connection.settimeout(10)
                line = self.rfile.readline(CLASSIFY_LIMIT)
                if len(line) >= CLASSIFY_LIMIT and not line.endswith(b"\n"):
                    raise RPCCodedError("request_too_large")
                request = json.loads(line)

                def connected():
                    readable, _, _ = select.select([self.connection], [], [], 0)
                    return not readable or bool(
                        self.connection.recv(1, socket.MSG_PEEK)
                    )

                def send_preview(position):
                    self.wfile.write(
                        (json.dumps({"preview_index": position}) + "\n").encode()
                    )
                    self.wfile.flush()

                preview = (
                    send_preview if request.get("stream_previews") is True else None
                )
                reply = state.handle(request, connected, preview)
            except (OSError, ValueError, KeyError, RuntimeError, sqlite3.Error) as exc:
                # Coded errors keep their stable identifier; unexpected ones
                # carry the message for diagnosis (this machine only).
                code = getattr(exc, "code", None)
                reply = {"error": code or f"{type(exc).__name__}: {exc}"}
            try:
                self.wfile.write((json.dumps(reply, allow_nan=False) + "\n").encode())
            except (BrokenPipeError, ConnectionResetError):
                pass

    class Server(socketserver.ThreadingUnixStreamServer):
        daemon_threads = True

    # Never unlink a live worker when recovering after interruption.
    if args.socket.exists():
        if not args.socket.is_socket():
            cli.error("socket path is occupied")
        with socket.socket(socket.AF_UNIX) as probe:
            try:
                probe.connect(str(args.socket))
            except ConnectionRefusedError:
                args.socket.unlink()
            else:
                cli.error("generation socket is already in use")
    with Server(str(args.socket), Handler) as server:
        os.chmod(args.socket, 0o600)
        worker = threading.Thread(target=state.reconcile, daemon=True)
        worker.start()
        server.timeout = 0.25
        for sig in (signal.SIGINT, signal.SIGTERM):
            signal.signal(sig, lambda *_: state.stopping.set())
        try:
            while not state.stopping.is_set():
                server.handle_request()
        finally:
            state.stopping.set()
            worker.join()
            args.socket.unlink(missing_ok=True)


if __name__ == "__main__":
    main()
