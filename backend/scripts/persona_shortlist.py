"""Score a small, already authorized set of quotations using local Qwen weights."""

import hashlib

from persona_reranker import CONTEXT_MAX_CHARS

WEIGHTS = "27cd75a405b9c1b46b59abfd88aaa209e6fed2a1972cde9b70e7659537c5e65b"
INSTRUCTION = (
    "Retrieve a podcast quotation that directly answers the question about its speaker. "
    "A comparison may require separate passages for each episode. Match the particular "
    "claim or example, including the way the speaker phrased a question."
)


class ShortlistReranker:
    def __init__(self, root, torch):
        from transformers import AutoModelForCausalLM, AutoTokenizer

        with (root / "model.safetensors").open("rb") as file:
            if hashlib.file_digest(file, "sha256").hexdigest() != WEIGHTS:
                raise ValueError("unexpected local shortlist reranker weights")
        self.torch = torch
        self.device = "mps" if torch.backends.mps.is_available() else "cpu"
        self.tokenizer = AutoTokenizer.from_pretrained(
            root, local_files_only=True, padding_side="left"
        )
        model = (
            AutoModelForCausalLM.from_pretrained(
                root,
                local_files_only=True,
                use_safetensors=True,
                dtype=torch.float16 if self.device == "mps" else torch.float32,
            )
            .eval()
            .to(self.device)
        )
        self.transformer = model.model
        answer_ids = self.tokenizer.convert_tokens_to_ids(["no", "yes"])
        self.head = model.lm_head.weight.detach()[answer_ids, :].contiguous()
        self.prefix = self.tokenizer.encode(
            '<|im_start|>system\nJudge whether the Document meets the requirements based on the Query and the Instruct provided. Note that the answer can only be "yes" or "no".<|im_end|>\n<|im_start|>user\n',
            add_special_tokens=False,
        )
        self.suffix = self.tokenizer.encode(
            "<|im_end|>\n<|im_start|>assistant\n<think>\n\n</think>\n\n",
            add_special_tokens=False,
        )

    # The reader's selection is kept in its own labelled segment with its own
    # budget so a long selection cannot crowd the candidate passage out of
    # the model input. The head carries what "这里/这个" refers to.
    CONTEXT_MAX_CHARS = CONTEXT_MAX_CHARS
    MAX_TOKENS = 384
    # Tokens reserved for the candidate passage whatever the question and
    # selection length (or the longest passage, if shorter); a long question
    # must not truncate every passage to the same prefix and make different
    # candidates score identically.
    PASSAGE_MIN_TOKENS = 160
    CONTEXT_MAX_TOKENS = 64
    # Below this many selection tokens the background is dropped rather than
    # shown as a bare label.
    CONTEXT_MIN_TOKENS = 8

    @classmethod
    def build_prompt(cls, instruction, query, context, passage):
        parts = [
            f"<Instruct>: {instruction}",
            f"<Query>: {query}",
        ]
        if context:
            parts.append(f"<Context>: {context[:cls.CONTEXT_MAX_CHARS]}")
        parts.append(f"<Document>: {passage}")
        return "\n".join(parts)

    def encode_prompts(self, instruction, query, context, passages):
        """Token ids per passage, each segment truncated within its own budget.

        The instruction, question, selection and passage are encoded
        separately. Every passage keeps PASSAGE_MIN_TOKENS (or all of the
        longest passage, if shorter). The question comes next, and the
        selection only takes what the question leaves: it explains what the
        question refers to and must not cut the question itself. All
        passages share the same question and selection, so their scores stay
        comparable.
        """
        encode = lambda text: self.tokenizer(text, add_special_tokens=False)["input_ids"]
        budget = self.MAX_TOKENS - len(self.prefix) - len(self.suffix)
        head = encode(f"<Instruct>: {instruction}\n<Query>: ")
        marker = encode("\n<Document>: ")
        documents = [encode(passage) for passage in passages]
        reserve = min(self.PASSAGE_MIN_TOKENS, max(map(len, documents), default=0))
        room = budget - len(head) - len(marker) - reserve
        question = encode(query)[: max(0, room)]
        background = []
        if context:
            label = encode("\n<Context>: ")
            space = min(self.CONTEXT_MAX_TOKENS, room - len(question)) - len(label)
            if space >= self.CONTEXT_MIN_TOKENS:
                background = label + encode(context[: self.CONTEXT_MAX_CHARS])[:space]
        fixed = head + question + background + marker
        return [fixed + document[: budget - len(fixed)] for document in documents]

    def order(
        self,
        query,
        passages,
        classifier_indices,
        semantic_indices,
        connected,
        preview=None,
        context="",
    ):
        if not isinstance(semantic_indices, list) or not all(
            type(i) is int and 0 <= i < len(passages) for i in semantic_indices
        ):
            raise ValueError("invalid semantic shortlist")
        selected = list(
            dict.fromkeys(
                classifier_indices[:12]
                + semantic_indices[:12]
                + list(range(min(4, len(passages))))
            )
        )[:26]
        # Evaluate strong candidates from both independent channels first. Final
        # scoring uses the same passages and batch order with or without a browser.
        first_choices = list(
            dict.fromkeys(
                classifier_indices[:3]
                + semantic_indices[:3]
                + [0]
                + classifier_indices[:6]
                + semantic_indices[:6]
            )
        )
        return self.score_candidates(query, passages, selected, first_choices, connected, preview, context)

    def score_candidates(self, query, passages, selected, first_choices, connected, preview=None, context=""):
        if not selected:
            return []
        tokens = self.encode_prompts(
            INSTRUCTION, query, context, [passages[i] for i in selected]
        )
        sequences = [self.prefix + t + self.suffix for t in tokens]
        first = [selected.index(i) for i in first_choices if i in selected][:6]
        remaining = sorted(
            (i for i in range(len(selected)) if i not in first),
            key=lambda i: len(sequences[i]),
        )
        batches = ([first] if first else []) + [remaining[i : i + 6] for i in range(0, len(remaining), 6)]
        scores = {}
        with self.torch.inference_mode():
            for batch_number, batch in enumerate(batches):
                if not connected():
                    raise InterruptedError("query disconnected")
                encoded = self.tokenizer.pad(
                    [{"input_ids": sequences[i]} for i in batch],
                    padding=True,
                    pad_to_multiple_of=32,
                    return_tensors="pt",
                ).to(self.device)
                # Only the last token's two class logits matter for relevance.
                last = self.transformer(**encoded, use_cache=False).last_hidden_state[
                    :, -1, :
                ]
                logits = (
                    self.torch.nn.functional.linear(last, self.head)
                    .float()
                    .cpu()
                    .tolist()
                )
                for i, (no, yes) in zip(batch, logits, strict=True):
                    scores[selected[i]] = yes - no
                if preview and batch_number == 0 and remaining:
                    preview(max(scores, key=scores.__getitem__))
        return sorted(selected, key=scores.__getitem__, reverse=True)
