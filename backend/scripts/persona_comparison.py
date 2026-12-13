"""Find the missing side of a comparison in the caller's authorized utterances."""

import collections
import hashlib
import json
import math
import re

WORDS = re.compile(r"[a-z0-9]+|(?=([\u3400-\u9fff]{2}))")


class RPCCodedError(RuntimeError):
    """Carries a stable error code through the RPC error field."""

    def __init__(self, code):
        super().__init__(code)
        self.code = code


def words(text):
    return collections.Counter(m[1] or m[0] for m in WORDS.finditer(text.lower()))


def comparison_sources(index, database, request, connected):
    docs = request["passages"]
    sides = request["sides"]
    if not 1 <= len(sides) <= 2 or not docs or not index.reranker or not index.reranker.shortlist:
        raise ValueError("comparison search unavailable")
    # Input order is the stable source locator order supplied by the caller.
    if any(not d.get("text") for d in docs):
        raise RPCCodedError("comparison_index_incomplete")
    keys = [hashlib.sha256(d["text"].encode()).hexdigest() for d in docs]
    with database(index.path) as db:
        blobs = dict(db.execute(
            "SELECT hash,vectors FROM embeddings WHERE generation=? AND hash IN (SELECT value FROM json_each(?))",
            (index.generation, json.dumps(sorted(set(keys)))),
        ))
    if any(k not in blobs for k in keys):
        raise ValueError("comparison index incomplete")
    np = index.encoder.np
    windows = [np.frombuffer(blobs[k], dtype="<f4").reshape(-1, 512) for k in keys]
    starts = np.cumsum([0] + [len(v) for v in windows][:-1])
    matrix = np.concatenate(windows)
    bags = [words(d["text"]) for d in docs]
    lengths = [sum(b.values()) for b in bags]
    avg = max(1, sum(lengths) / len(bags))
    frequency = collections.Counter(w for b in bags for w in b)
    result = []
    for side in sides:
        if not connected():
            raise InterruptedError("comparison cancelled")
        query = side["query"]
        vector = index.encoder.query(query, False)[0]
        dense = np.maximum.reduceat(matrix @ vector, starts)
        dense_order = sorted(range(len(docs)), key=lambda i: -dense[i])
        terms = set(words(query))
        scores = []
        for bag, length in zip(bags, lengths, strict=True):
            norm = 1.2 * (.25 + .75 * length / avg)
            scores.append(sum(
                math.log1p((len(bags) - frequency[w] + .5) / (frequency[w] + .5))
                * 2.2 * bag[w] / (norm + bag[w]) for w in terms & bag.keys()
            ))
        lexical = sorted((i for i, v in enumerate(scores) if v > 0), key=lambda i: -scores[i])
        fused = collections.Counter()
        for weight, ranking in ((1, dense_order), (.8, lexical)):
            for rank, i in enumerate(ranking):
                fused[i] += weight / (30 + rank)
        order = sorted(range(len(docs)), key=lambda i: -fused[i])
        local = [i for i in order if docs[i]["episode"] == side["episode"]][:14]
        chosen = list(dict.fromkeys(local + order))[:20]
        passages = [docs[i]["text"] + " 《" + docs[i]["title"] + "》" for i in chosen]
        if not index.reranker.lock.acquire(timeout=.15):
            raise RPCCodedError("ranker_busy")
        try:
            ranked = index.reranker.shortlist.score_candidates(
                query, passages, list(range(len(chosen))), [], connected
            )
        finally:
            index.reranker.lock.release()
        result.append([chosen[i] for i in ranked])
    return {"orders": result}
