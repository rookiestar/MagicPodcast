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
from pathlib import Path

from persona_reranker import comparison_facets
from persona_comparison import RPCCodedError, comparison_sources

MODEL_SHA = "354763b9b1357bc9c44f62c6be2276321081ed2567773608c0d0785b61d5a026"
# Local RPC request cap; an over-limit line is classified by size before any
# JSON parsing so oversized requests get their own error code.
CLASSIFY_LIMIT = 10 << 20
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

    def _encode_query(self, text, compare=False):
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
                clauses = comparison_facets(text) or clauses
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
        with index(self.path) as db:
            db.execute("PRAGMA journal_mode=WAL")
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
            "since": time.time(),
            "attempts": 0,
            "recorded": False,
        }
        failure["attempts"] += 1
        failure["error"] = type(exc).__name__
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
                if version == completed_version:
                    self.wakeup.wait(2)
                    continue
                rows = self.reconcile_links()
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
                    completed_version = version
                    self.clear_failure()
            except Exception as exc:
                # Any fault, not only storage errors, backs off and retries in
                # place; an escaped exception would end the worker silently.
                self.record_failure(exc)
                retry_at = time.monotonic() + self.retry_delay(
                    self.failure["attempts"]
                )
                print(
                    "index reconcile failed:",
                    type(exc).__name__,
                    "attempt",
                    self.failure["attempts"],
                    "recorded",
                    self.failure["recorded"],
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
        query = self.encoder.query(request["query"], compare)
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
            "facets": comparison_facets(request["query"]) if compare else [],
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
            raise RuntimeError(result["error"])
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
                reply = {"error": getattr(exc, "code", None) or type(exc).__name__}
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
