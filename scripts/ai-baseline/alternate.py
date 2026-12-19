"""Pair two frozen browser plans by question, tier and browser state."""
import argparse
import json
from pathlib import Path


def alternate(candidate, baseline, old_origin):
    def index(plan):
        rows = {(r["question"], r["profile"], r["browser_state"], r["fast"]): r for r in plan}
        if len(rows) != len(plan):
            raise ValueError("duplicate attempt")
        return rows

    new, old = index(candidate), index(baseline)
    if len(new) != 120 or len(old) != 84:
        raise ValueError("full plans required")
    # Baseline priority is fixed by profile, so its UI has no Fast checkbox.
    result = []
    for state in ("cold", "warm"):
        for i in range(12):
            for profile in ("quick", "balanced", "deep"):
                q = profile[0].upper() + f"{i+1:02d}"
                modes = [profile]
                if profile == "quick" and i < 6:
                    modes.append("balanced")
                reverse = (i + (state == "warm")) % 2
                for mode in modes[::-1] if reverse else modes:
                    key = (q, mode, state, False)
                    a, b = old.pop(key), new.pop(key)
                    if b["origin"] == old_origin or a["device"] != b["device"]:
                        raise ValueError("separate origins and identical devices required")
                    pair = [dict(a, origin=old_origin), b]
                    result.extend(pair[::-1] if reverse else pair)
    # Add Fast only after all standard comparisons.
    for i in range(6):
        for profile in ("quick", "balanced", "deep"):
            for state in ("cold", "warm"):
                result.append(new.pop((profile[0].upper()+f"{i+1:02d}", profile, state, True)))
    if old or new or len({r["attempt"] for r in result}) != 204:
        raise ValueError("attempt mismatch")
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("candidate", type=Path)
    parser.add_argument("baseline", type=Path)
    parser.add_argument("--old-origin", default="http://127.0.0.1:13147")
    args = parser.parse_args()
    print(json.dumps(alternate(json.loads(args.candidate.read_text()),
                               json.loads(args.baseline.read_text()), args.old_origin)))
