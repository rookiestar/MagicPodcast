"""Read a local CC-CEDICT release and look up potential English equivalents."""

import gzip
import hashlib
import re
from collections import defaultdict

# Discard grammatical scaffolding from short dictionary glosses.
STOP = frozenset(
    "the and for from into with without one two use used take make about someone something person people place certain rather such that this their another one's also kind type form way usually which when where what doing oneself prep adjective noun verb fig".split()
)


class BilingualDictionary:
    def __init__(self, path):
        self.words = defaultdict(set)
        with path.open("rb") as archive:
            self.sha256 = hashlib.file_digest(archive, "sha256").hexdigest()
        with gzip.open(path, "rt", encoding="utf-8") as data:
            for line in data:
                if line.startswith("#"):
                    continue
                match = re.match(r"\S+ (\S+) \[.+?\] /(.+)/", line)
                if not match or not 2 <= len(match[1]) <= 10:
                    continue
                for gloss in match[2].split("/")[:3]:
                    if re.search(
                        r"CL:|variant|surname|abbr\. for|see also", gloss, re.I
                    ):
                        continue
                    plain = re.sub(r"\([^)]*\)|\[[^]]*\]", " ", gloss)
                    terms = re.findall(r"[A-Za-z]{3,}", plain.lower())
                    if len(terms) <= 4:
                        self.words[match[1]].update(t for t in terms if t not in STOP)

    def lookup(self, question):
        result = {}
        for i in range(len(question)):
            for end in range(i + 2, min(i + 10, len(question)) + 1):
                phrase = question[i:end]
                if phrase in self.words and self.words[phrase]:
                    result[phrase] = sorted(self.words[phrase])
        return result
