"""Local relevance scoring over passages already admitted by contentsearch."""

import hashlib
import re
import threading

UNSCORED_FACET = -1000.0
# Characters of the reader's selection shown to either ranking model.
CONTEXT_MAX_CHARS = 120
WEIGHTS = "ced967c45fd1902eb92716c9ceeca7c95a936770ea9db611f5a841b926e33fbd"


def comparison_facets(question):
    clauses = [
        s.strip()
        for s in re.split(r"[。？！?!；;，,\n]", question)
        if len(s.strip()) >= 4
    ]
    facets = []
    pairs = []
    for clause in clauses:
        # "这两处的具体意思分别是什么" adds no topic. Keeping it as a query
        # would remove an actual comparison subject from the two available slots.
        if re.fullmatch(
            r"(?:这|那)?(?:两者|两处|两次|二者|它们|这两点)?(?:的)?(?:具体)?(?:意思|区别|看法|说法|差异|原因)?(?:又)?(?:分别)?(?:是)?(?:什么|怎样|如何)(?:呢|吗)?",
            clause,
        ):
            continue
        for cue in ("分别谈谈", "分别讲讲", "分别", "一个是", "另一个是"):
            if cue in clause:
                clause = clause.partition(cue)[2].strip() or clause
                break
        parts = [
            s.strip()
            for s in re.split(r"以及|还是|与|和|、", clause)
            if len(s.strip()) >= 3
        ]
        if len(parts) == 2:
            pairs.append(parts)
            facets.extend(parts)
        else:
            facets.append(clause)
    # A question may name two contexts and then specify their two respective
    # concerns. Keep each concern with its context when both pairs are explicit.
    if len(pairs) >= 2:
        return ["，".join(pair) for pair in zip(pairs[0], pairs[-1])]
    return list(dict.fromkeys(f for f in facets if f != question))[-2:]


class PassageReranker:
    def __init__(self, root, torch, shortlist_root=None):
        from transformers import AutoModelForSequenceClassification, AutoTokenizer

        with (root / "model.safetensors").open("rb") as weights:
            if hashlib.file_digest(weights, "sha256").hexdigest() != WEIGHTS:
                raise ValueError("unexpected local reranker weights")
        self.torch = torch
        self.device = "mps" if torch.backends.mps.is_available() else "cpu"
        self.tokenizer = AutoTokenizer.from_pretrained(root, local_files_only=True)
        self.model = (
            AutoModelForSequenceClassification.from_pretrained(
                root,
                local_files_only=True,
                use_safetensors=True,
                dtype=torch.float16 if self.device == "mps" else torch.float32,
            )
            .eval()
            .to(self.device)
        )
        self.shortlist = None
        if shortlist_root:
            from persona_shortlist import ShortlistReranker

            self.shortlist = ShortlistReranker(shortlist_root, torch)
        self.lock = threading.Lock()
        self.peak_driver_bytes = 0

    def scores(self, query, docs, check):
        # Group passages by actual token length. Fixed padding multiples avoid
        # compiling a different Metal graph for every arbitrary input shape.
        pairs = [(query, doc) for doc in docs]
        encoded = self.tokenizer(pairs, truncation=True, max_length=384)
        order = sorted(range(len(docs)), key=lambda i: len(encoded["input_ids"][i]))
        result = [0.0] * len(docs)
        for start in range(0, len(docs), 8):
            if not check():
                raise InterruptedError("query disconnected")
            selected = order[start : start + 8]
            inputs = self.tokenizer.pad(
                [{key: values[i] for key, values in encoded.items()} for i in selected],
                padding=True,
                pad_to_multiple_of=32,
                return_tensors="pt",
            ).to(self.device)
            with self.torch.inference_mode():
                values = self.model(**inputs).logits.flatten().float().cpu().tolist()
                for i, value in zip(selected, values, strict=True):
                    result[i] = value
                if self.device == "mps":
                    self.peak_driver_bytes = max(
                        self.peak_driver_bytes, self.torch.mps.driver_allocated_memory()
                    )
        return result

    def rank(self, request, check, preview=None):
        query = request["query"]
        context = request.get("query_context", "")
        docs = request["passages"]
        if (
            not isinstance(query, str)
            or not isinstance(context, str)
            or not isinstance(docs, list)
            or len(docs) > (192 if request.get("compare") else 96)
            or not all(isinstance(d, str) for d in docs)
        ):
            raise ValueError("invalid reranking request")
        if not self.lock.acquire(timeout=0.15):
            raise RuntimeError("reranker busy")
        try:
            aliases = request.get("aliases") or {}

            def enriched(text):
                terms = [
                    cn + " " + " ".join(words[:2])
                    for cn, words in sorted(aliases.items())
                    if cn in text
                ]
                return text + (" " + "、".join(terms[:8]) if terms else "")

            # The selection says what "这里/这个" refers to. Only its head joins
            # the question, so a long selection cannot crowd the passage out of
            # the pair input. Facets stay derived from the question alone.
            topic = query + ("\n" + context[:CONTEXT_MAX_CHARS] if context else "")
            scores = self.scores(enriched(topic), docs, check)
            facets = comparison_facets(query) if request.get("compare") else []
            hints = request.get("facet_indices") or []
            full = sorted(range(len(docs)), key=scores.__getitem__, reverse=True)
            facet_scores = []
            for n, facet in enumerate(facets):
                if len(docs) <= 96:
                    facet_scores.append(self.scores(enriched(facet), docs, check))
                    continue
                nominated = (hints[n] or []) if n < len(hints) else []
                if any(type(i) is not int or not 0 <= i < len(docs) for i in nominated):
                    raise ValueError("invalid facet candidate")
                selected = list(dict.fromkeys(full[:36] + nominated[:40]))
                values = self.scores(
                    enriched(facet), [docs[i] for i in selected], check
                )
                evidence = [UNSCORED_FACET] * len(docs)
                for i, score in zip(selected, values, strict=True):
                    evidence[i] = score
                facet_scores.append(evidence)
            result = {"scores": scores, "facets": facet_scores}
            if (
                self.shortlist
                and not request.get("compare")
                and "semantic_indices" in request
            ):
                result["refined_order"] = self.shortlist.order(
                    query, docs, full, request["semantic_indices"] or [], check,
                    preview, context,
                )
                if self.device == "mps":
                    self.peak_driver_bytes = max(
                        self.peak_driver_bytes, self.torch.mps.driver_allocated_memory()
                    )
            return result
        finally:
            self.lock.release()
