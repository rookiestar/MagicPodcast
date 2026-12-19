"""Score frozen persona retrieval runs. Inputs contain private evidence; stdout contains only question IDs and ranks."""

import argparse
import collections
import datetime
import hashlib
import json
import math
from pathlib import Path

SIZES = {"exact": 10, "para": 14, "cross": 8, "gap": 8}


def read_rows(path):
    rows = [json.loads(line) for line in path.read_text().splitlines() if line.strip()]
    indexed = {r["id"]: r for r in rows}
    if len(indexed) != len(rows):
        raise ValueError("duplicate question ID in " + path.name)
    return indexed


def source_key(hit):
    return (
        hit["person_id"],
        hit["episode_id"],
        hit["source_version"],
        hit["fragment_order"],
        hit["text"],
    )


def comparison_trace(question, result, positions):
    """Report only ranks and stage codes. A missing stage has no measured rank."""
    diag = result["diagnostics"]
    coverage = result.get("coverage") or {}
    status = coverage.get("comparison")
    if not status:
        status = "skipped" if result.get("comparison_requested") else "not_triggered"
    rows = []
    for group, final in zip(question["required_groups"], positions, strict=True):
        episode = group[0]["episode_id"]
        expected = {
            f"{ref['episode_id']}/{ref['source_version']}/{ref['fragment_order']}"
            for ref in group
        }

        def position(keys):
            return next((i for i, key in enumerate(keys, 1) if key in expected), None)

        initial = position(result["initial"])
        ranks = []
        for target, order in zip(diag.get("targets", []), result.get("rankings") or []):
            overall = position(order)
            other_episode = target and target != episode
            if other_episode and overall is None:
                continue
            local = [key for key in order if key.startswith(f"{episode}/")]
            detail = {"overall": overall, "episode": position(local)}
            if other_episode:
                detail["other_episode"] = True
            ranks.append(detail)
        if final is not None:
            outcome = "retained"
        elif initial or any(r["overall"] for r in ranks):
            outcome = "lost_at_merge"
        elif ranks:
            outcome = "not_returned"
        elif status == "refined":
            outcome = "episode_not_targeted"
        else:
            outcome = status
        rows.append({"initial": initial, "supplement": ranks, "final": final,
                     "outcome": outcome})
    return {
        "status": status,
        "reason": diag.get("reason") or coverage.get("semantic_failure"),
        "initial_ms": result.get("initial_ms"),
        "model_ms": diag["model_ms"],
        "ranking_ms": diag["ranking_ms"],
        "sides": rows,
    }


def rank(questions, run):
    if set(run) != {q["id"] for q in questions}:
        raise ValueError(
            "each scheduled question needs an observation, including failures"
        )
    counts = collections.Counter()
    ranks = {}
    for q in questions:
        result = run[q["id"]]
        hits = result.get("hits") or []
        required = q["required_groups"]
        positions = []
        for group in required:
            accepted = {source_key(ref) for ref in group}
            positions.append(
                next(
                    (n for n, hit in enumerate(hits, 1) if source_key(hit) in accepted),
                    None,
                )
            )
        window = 10 if q["category"] == "cross" else 5
        found = bool(positions) and all(pos and pos <= window for pos in positions)
        if found:
            counts[q["category"]] += 1
        ranks[q["id"]] = {
            "positions": positions,
            "hit": found,
            "search_error": bool(result.get("error")),
        }
        if q["category"] == "cross" and "diagnostics" in result:
            ranks[q["id"]]["comparison"] = comparison_trace(q, result, positions)
    return dict(counts), ranks


def candidate_volume(run):
    return dict(
        sorted(
            collections.Counter(
                len(row.get("hits") or []) for row in run.values()
            ).items()
        )
    )


def quantile(samples, fraction):
    # A missing endpoint takes the worst rank, including errors and timeouts.
    values = sorted(math.inf if s is None else s for s in samples)
    if not values:
        return None
    value = values[math.ceil(fraction * len(values)) - 1]
    return value if math.isfinite(value) else None


SCENARIO = ("device", "browser_state", "model_state", "load", "expected_path")


def confirmed_paragraph_time(row, review, visible_rule=True):
    """Time the reviewed paragraph under one timing rule.

    The visible rule times only paragraphs the reader could actually see,
    whatever frame source the review recorded. Painted text alone may sit
    offscreen or under another layer, so it never substitutes for a visible
    record: the wait stays unresolved with a gap reason instead of adopting
    the earlier layout time. A round whose recorded citation failed
    verification is not timed either. The recorded rule reproduces how
    historical reviews were scored: their own frame source, painted text by
    default.
    """
    recorded_source = review.get("frame_source", "paragraphs")
    if recorded_source not in ("viewport_paragraphs", "paragraphs"):
        raise ValueError("unknown browser paragraph source")

    def matching(frames):
        return [
            frame["ms"]
            for frame in row.get(frames, [])
            if hashlib.sha256(frame["text"].encode()).hexdigest()
            == review.get("paragraph_sha256")
        ]

    never_painted = "selected text was never painted for " + review["attempt"]
    if not visible_rule:
        matches = matching(recorded_source)
        if not matches:
            raise ValueError(never_painted)
        return min(matches), recorded_source, None
    source = "viewport_paragraphs"
    if row.get("preview_verified") is False:
        return None, source, "unverified_citation_in_round"
    matches = matching(source)
    if matches:
        return min(matches), source, None
    if not matching("paragraphs"):
        raise ValueError(never_painted)
    if source not in row:
        return None, source, "no_visible_paragraph_record"
    return None, source, "painted_but_never_visible"


def apply_frame_reviews(attempts, reviews, visible_rule=True):
    by_id = {row["attempt"]: row for row in attempts}
    seen = set()
    for review in reviews:
        attempt = review["attempt"]
        if attempt not in by_id or attempt in seen:
            raise ValueError("unknown or duplicate frame review")
        seen.add(attempt)
        if (
            not review.get("reviewer", "").strip()
            or not review.get("reason", "").strip()
        ):
            raise ValueError("each frame review needs a reviewer and a reason")
        row = by_id[attempt]
        row.pop("effective_answer_source", None)
        row.pop("effective_answer_gap", None)
        if review["status"] == "no_supported_answer":
            row["effective_answer_ms"] = None
            continue
        if review["status"] != "supported":
            raise ValueError("unknown frame review status")
        ms, source, gap = confirmed_paragraph_time(row, review, visible_rule)
        row["effective_answer_ms"] = ms
        row["effective_answer_source"] = source
        if gap:
            row["effective_answer_gap"] = gap


FIRST_ANSWER_RULES = (
    (
        "recorded_rule",
        False,
        "each review's own frame source, painted paragraphs by default, "
        "including text a reader may never have seen",
    ),
    (
        "visible_rule",
        True,
        "only paragraphs the reader could actually see, in rounds whose "
        "citation was not rejected",
    ),
)


def first_answer_recalculation(attempts, reviews, categories, schedule=None):
    """Recompute recorded first-answer waits under both timing rules.

    Historical records stay in a separate table from new samples. Each rule
    is scored per cell by the same timing report as new samples, so the
    recorded rule reproduces the original uniform 30-second results; the
    visible rule shows which waits the same records can still prove.
    Attempts that cannot prove a visible time keep their slot in the
    denominator with the reason, instead of falling back to layout times.
    """
    statuses = {review["attempt"]: review["status"] for review in reviews}
    tables = {}
    for name, visible_rule, description in FIRST_ANSWER_RULES:
        scored = [
            {k: v for k, v in row.items() if not k.startswith("effective_answer")}
            for row in attempts
        ]
        apply_frame_reviews(scored, reviews, visible_rule)
        rows = [
            {
                "attempt": row["attempt"],
                "question": row.get("question"),
                "category": categories.get(row.get("question"), "unknown"),
                "effective_ms": row.get("effective_answer_ms"),
                "frame_source": row.get("effective_answer_source"),
                "gap": "no_supported_answer"
                if statuses[row["attempt"]] == "no_supported_answer"
                else row.get("effective_answer_gap"),
                "failed": any(row.get(k) for k in ("error", "failure", "timeout")),
                "actual_path": row.get("actual_path"),
            }
            for row in sorted(scored, key=lambda r: r["attempt"])
            if row["attempt"] in statuses
        ]
        cells = [
            {
                **{k: cell[k] for k in ("arm", *SCENARIO, "measurement")},
                "answer": cell["answer"],
                **(
                    {"answer_by_question_budget": cell["answer_by_question_budget"]}
                    if "answer_by_question_budget" in cell
                    else {}
                ),
            }
            for cell in timing_report(scored, schedule, question_categories=categories)
            if "answer" in cell
        ]
        tables[name] = {
            "description": description,
            "rows": rows,
            "timed": sum(r["effective_ms"] is not None for r in rows),
            "failures": sum(r["failed"] for r in rows),
            "gaps": dict(
                sorted(
                    collections.Counter(
                        r["gap"] for r in rows if r["gap"]
                    ).items()
                )
            ),
            "cells": cells,
        }
    recorded = {
        r["attempt"]: r["effective_ms"] for r in tables["recorded_rule"]["rows"]
    }
    visible = {
        r["attempt"]: r["effective_ms"] for r in tables["visible_rule"]["rows"]
    }
    changed = [
        {"attempt": a, "recorded_ms": recorded[a], "visible_ms": visible[a]}
        for a in sorted(recorded)
        if recorded[a] != visible[a]
    ]
    return {"tables": tables, "changed": changed}


def preview_reference_report(questions, observations):
    """Compare the first verified quotation with the approved reference groups."""
    by_id = {q["id"]: q for q in questions}
    counts = collections.defaultdict(collections.Counter)
    for row in observations:
        question = by_id[row["question"]]
        if not question["required_groups"]:
            continue
        bucket = counts[(row["arm"], question["category"])]
        bucket["attempts"] += 1
        location = row.get("preview_location") or {}
        if row.get("preview_verified") is not True:
            continue
        bucket["verified"] += 1
        if any(
            str(hit["person_id"]) == str(location.get("personId"))
            and str(hit["episode_id"]) == str(location.get("episodeId"))
            and hit["source_version"] == location.get("sourceVersion")
            and str(hit["fragment_order"]) == str(location.get("fragmentOrder"))
            for group in question["required_groups"]
            for hit in group
        ):
            bucket["matches_any_reference_group"] += 1
    return [
        {
            "arm": arm,
            "category": category,
            "attempts": count["attempts"],
            "verified": count["verified"],
            "matches_any_reference_group": count["matches_any_reference_group"],
        }
        for (arm, category), count in sorted(counts.items())
    ]


def relevant_quote_waits(questions, observations):
    """Time until a verified, on-screen quotation matches any accepted reference."""
    by_id = {q["id"]: q for q in questions}
    samples = collections.defaultdict(list)
    for row in observations:
        required = by_id[row["question"]]["required_groups"]
        if not required or "quotation_frames" not in row:
            continue
        refs = {
            (
                str(h["person_id"]),
                str(h["episode_id"]),
                h["source_version"],
                str(h["fragment_order"]),
            )
            for group in required
            for h in group
        }
        times = []
        for frame in row["quotation_frames"]:
            location = frame["location"]
            key = tuple(
                str(location.get(field, ""))
                for field in ("personId", "episodeId", "sourceVersion", "fragmentOrder")
            )
            if frame.get("verified") and key in refs:
                times.append(frame["ms"])
        # A title-only legacy source becomes readable on the transcript page.
        if (
            row.get("link_verified")
            and row.get("first_source_observed_at") == "verified_transcript_paint"
        ):
            at = row["located"]
            key = (
                str(by_id[row["question"]]["person_id"]),
                str(at["episode_id"]),
                at["source_version"],
                str(at["fragment_order"]),
            )
            if key in refs and row.get("source") is not None:
                times.append(row["source"])
        labels = tuple(row.get(k) for k in ("arm", *SCENARIO)) + (
            row.get("measurement", "full_answer"),
        )
        samples[labels].append(min(times) if times else None)
    return [
        {
            **dict(zip(("arm", *SCENARIO, "measurement"), labels)),
            "n": len(values),
            "missing": values.count(None),
            "p50_ms": quantile(values, 0.5),
            "p95_ms": quantile(values, 0.95),
        }
        for labels, values in sorted(samples.items())
    ]


def concurrent_load_evidence(attempts, events):
    jobs = collections.Counter()
    job_intervals = []
    for event in events:
        if event.get("ok"):
            start = datetime.datetime.fromisoformat(event["started"]).timestamp()
            end = datetime.datetime.fromisoformat(event["ended"]).timestamp()
            job_intervals.append((start, end, event["kind"]))

    jobs_seen = set()
    trials_by_kind = collections.Counter()
    observed = 0
    all_three = 0
    for row in attempts:
        click = row.get("started_epoch_ms")
        span = max(
            row.get("complete") or 0,
            (row.get("failure") or {}).get("ms") or 0,
            (row.get("source") or 0) + (row.get("link_ms") or 0),
        )
        if not isinstance(click, (int, float)):
            continue
        link_end = row.get("link_end_epoch_ms")
        if isinstance(link_end, (int, float)):
            span = max(span, link_end - click)
        if span <= 0:
            continue
        start, end = click / 1000, (click + span) / 1000
        kinds = set()
        for i, (job_start, job_end, kind) in enumerate(job_intervals):
            if job_start < end and job_end > start:
                kinds.add(kind)
                if i not in jobs_seen:
                    jobs[kind] += 1
                    jobs_seen.add(i)
        trials_by_kind.update(kinds)
        before = row.get("model_at_submission", row.get("model_before")) or {}
        after = row.get("model_after") or {}
        counter = (
            "backfill_encoded_texts"
            if "backfill_encoded_texts" in before
            else "encoded_texts_since_start"
        )
        progress = (
            before.get("process_started_at") is not None
            and before["process_started_at"] == after.get("process_started_at")
            and before.get("backfill_generation", before.get("generation")) is not None
            and before.get("backfill_generation", before.get("generation"))
            == after.get("backfill_generation", after.get("generation"))
            and isinstance(before.get(counter), int)
            and isinstance(after.get(counter), int)
            and after[counter] > before[counter]
        )
        progress_times = after.get("backfill_progress_epoch_ms")
        if progress_times is not None:
            progress = progress and any(click <= at <= click + span for at in progress_times)
        if progress:
            observed += 1
            if {"feed", "transcript"} <= kinds:
                all_three += 1
    return {
        "trials_with_vector_progress": observed,
        "trials_with_job_overlap": dict(trials_by_kind),
        "trials_with_all_three": all_three,
        "completed_jobs_overlapping_cell": dict(jobs),
        "verified": all_three >= 20 and all_three == len(attempts),
    }


def actual_path_pairs(new, old, path):
    """Match separate submissions by question and its occurrence in the schedule."""
    by_question = collections.defaultdict(collections.deque)
    for trial in old:
        by_question[(trial["question"], trial.get("direct_evidence_expected", True))].append(trial)
    times = []
    unmatched_new = 0
    path_mismatched = 0
    for trial in new:
        key = (trial["question"], trial.get("direct_evidence_expected", True))
        if not by_question[key]:
            unmatched_new += 1
            continue
        other = by_question[key].popleft()
        if trial.get("actual_path") != other.get("actual_path") or path not in (
            trial.get("actual_path"),
            other.get("actual_path"),
        ):
            path_mismatched += 1
            continue
        pair = tuple(
            None if any(r.get(k) for k in ("error", "failure", "timeout")) else r.get("complete")
            for r in (trial, other)
        )
        times.append(pair)
    valid = [t for t in times if None not in t]
    return {
        "pairs": len(times),
        "valid_pairs": len(valid),
        "failed_pairs": len(times) - len(valid),
        "path_mismatched_pairs": path_mismatched,
        "unmatched_new_attempts": unmatched_new,
        "unmatched_baseline_attempts": sum(len(q) for q in by_question.values()),
        "candidate_p95_ms": quantile([t[0] for t in valid], 0.95),
        "baseline_p95_ms": quantile([t[1] for t in valid], 0.95),
    }


def library_answer_budgets(attempts, categories):
    """Compare each scheduled question against its pre-labelled first-answer budget."""
    buckets = {}
    gaps = collections.Counter()
    for trial in attempts:
        category = categories[trial["question"]]
        label = "cross_episode" if category == "cross" else "ordinary"
        bucket = buckets.setdefault(label, {
            # 2026-12-16: ordinary library questions moved from 30 s to 40 s,
            # the same budget as cross-episode questions. The uniform 30 s
            # score in timing_report stays as the original-spec result.
            "limit_ms": 40000,
            "attempts": 0, "within_budget": 0, "missing": 0,
        })
        value = trial.get("effective_answer_ms")
        failed = any(trial.get(key) for key in ("error", "failure", "timeout"))
        rerouted = trial.get("actual_path") != "library"
        if rerouted or failed:
            value = None
        elif value is None and trial.get("effective_answer_gap"):
            gaps[trial["effective_answer_gap"]] += 1
        bucket["attempts"] += 1
        bucket["missing"] += value is None
        bucket["within_budget"] += value is not None and value <= bucket["limit_ms"]
    total = len(attempts)
    within = sum(b["within_budget"] for b in buckets.values())
    return {
        "n": total, "within_budget": within, "by_type": buckets,
        "unproven_visible_gaps": dict(sorted(gaps.items())),
        "gate": total >= 20 and within >= math.ceil(total * 0.95),
    }


def timing_report(rows, schedule=None, background_events=(), question_categories=None):
    attempts_by_id = {r["attempt"]: r for r in rows}
    if len(attempts_by_id) != len(rows):
        raise ValueError("duplicate browser attempt")
    if schedule is not None:
        planned = {r["attempt"]: r for r in schedule}
        if len(planned) != len(schedule) or set(attempts_by_id) - planned.keys():
            raise ValueError("invalid or unexpected scheduled browser attempt")
        for key, trial in planned.items():
            observed = attempts_by_id.get(key)
            if observed and any(
                observed.get(k) != trial.get(k)
                for k in (
                    "arm",
                    "question",
                    "measurement",
                    "direct_evidence_expected",
                    *SCENARIO,
                )
            ):
                raise ValueError("browser attempt differs from schedule: " + key)
            if not observed:
                attempts_by_id[key] = {**trial, "error": "missing_attempt"}
        attempts_by_id = {key: attempts_by_id[key] for key in planned}
    groups = collections.defaultdict(list)
    for r in attempts_by_id.values():
        groups[
            (
                *tuple(r.get(k) for k in ("arm", *SCENARIO)),
                r.get("measurement", "full_answer"),
            )
        ].append(r)
    report = []
    cells = {}
    for labels, attempts in sorted(groups.items()):
        row = dict(zip(("arm", *SCENARIO, "measurement"), labels))
        row["attempts"] = len(attempts)
        if row["load"] == "feed_transcript_backfill":
            row["background"] = concurrent_load_evidence(attempts, background_events)
        row["timeouts"] = sum(bool(r.get("timeout")) for r in attempts)
        row["failed_attempts"] = [
            r["attempt"]
            for r in attempts
            if r.get("error") or r.get("failure") or r.get("timeout")
        ]
        row["actual_routes"] = dict(
            collections.Counter(r.get("actual_path", "unknown") for r in attempts)
        )
        row["wrong_destinations"] = sum(
            r.get("link_verified") is False for r in attempts
        )
        web = row["expected_path"] == "web"
        limits = {
            "source": ("source", 6000 if row["browser_state"] == "cold" else 2500),
            "answer": ("effective_answer_ms", 90000 if web else 30000),
            "complete": ("complete", 120000 if web else 45000),
            "link": ("link_ms", 2000),
            "status": ("status", None),
        }
        for name, (field, limit) in limits.items():
            if row["measurement"] in {
                "source_and_link",
                "ranked_source_and_link",
            } and name not in {
                "source",
                "link",
                "status",
            }:
                continue
            eligible = [
                r
                for r in attempts
                if name not in ("source", "link")
                or r.get("direct_evidence_expected", True)
            ]
            if not eligible:
                continue
            values = []
            for r in eligible:
                value = r.get(field)
                if name == "source" and r.get("preview_verified") is not True:
                    value = None
                if name == "link" and r.get("link_verified") is not True:
                    value = None
                if name in ("answer", "complete") and (
                    r.get("actual_path") != row["expected_path"]
                    or name == "complete"
                    and (r.get("error") or r.get("failure") or r.get("timeout"))
                ):
                    value = None
                values.append(value)
            p95 = quantile(values, 0.95)
            row[name] = {
                "n": len(values),
                "missing": values.count(None),
                "p50_ms": quantile(values, 0.50),
                "p95_ms": p95,
                "enough_trials": len(values) >= 20,
            }
            if limit is not None:
                row[name]["gate"] = (
                    len(values) >= 20 and p95 is not None and p95 <= limit
                )
        if question_categories is not None and row["expected_path"] == "library" and "answer" in row:
            row["answer_by_question_budget"] = library_answer_budgets(attempts, question_categories)
        cells[labels] = row
        report.append(row)
    for labels, row in cells.items():
        if labels[0] != "B":
            continue
        if row["measurement"] in {"source_and_link", "ranked_source_and_link"}:
            row["preview_gates_passed"] = (
                row.get("background", {}).get("verified", True)
                and not row["wrong_destinations"]
                and all(row.get(k, {}).get("gate", False) for k in ("source", "link"))
            )
            continue
        questions = collections.Counter(
            (a["question"], a.get("direct_evidence_expected", True))
            for a in groups[labels]
        )
        comparisons = {}
        for arm in ("A", "A_aux"):
            baseline_labels = (arm, *labels[1:])
            old = cells.get(baseline_labels, {}).get("complete", {})
            paired = questions == collections.Counter(
                (a["question"], a.get("direct_evidence_expected", True))
                for a in groups.get(baseline_labels, [])
            )
            actual = actual_path_pairs(groups[labels], groups.get(baseline_labels, []), row["expected_path"])
            same_load = row.get("background", {}).get("verified", True) and cells.get(
                baseline_labels, {}
            ).get("background", {}).get("verified", True)
            comparable = bool(
                paired and same_load and actual["valid_pairs"] >= 20
                and actual["candidate_p95_ms"] is not None
                and actual["baseline_p95_ms"] is not None
            )
            actual["gate"] = (
                actual["candidate_p95_ms"] <= 1.10 * actual["baseline_p95_ms"]
            ) if comparable else None
            entry = {
                "comparable": comparable,
                "baseline_complete_p95_ms": old.get("p95_ms"),
                "matched_actual_path": actual,
            }
            if arm == "A_aux":
                # In-library relative speed is decided only by the auxiliary
                # baseline's same-question pairs where both sides actually
                # took the expected in-library route.
                entry["gate"] = actual["gate"]
            else:
                # The real baseline stays the quality reference; its whole-group
                # times never decide relative speed under the adjusted rule.
                entry["gate"] = None
                entry["reason"] = (
                    "real baseline is kept for quality and raw results; "
                    "relative speed is judged against the auxiliary baseline"
                )
            comparisons[arm] = entry
        row["relative_to"] = comparisons
        row["real_baseline_relative_speed"] = "undetermined"
        if row["expected_path"] == "web":
            # Web fallback waits are judged by absolute deadlines and failure
            # counts; no baseline relative speed applies to this route.
            row["complete_relative_gate"] = None
            relative_ok = True
        else:
            row["complete_relative_gate"] = comparisons["A_aux"]["gate"] is True
            relative_ok = row["complete_relative_gate"]
        # The uniform 30-second answer P95 and the pre-labelled 30/40-second
        # budgets are alternative first-answer rules, so each verdict below
        # takes exactly one of them on top of the shared gates.
        shared_gates = (
            relative_ok
            and row.get("background", {}).get("verified", True)
            and not row["wrong_destinations"]
            and all(
                row[k]["gate"]
                for k in ("source", "complete", "link")
                if k in row
            )
        )
        row["speed_gates_passed"] = shared_gates and (
            "answer" not in row or row["answer"]["gate"]
        )
        if "answer_by_question_budget" in row:
            row["speed_gates_with_cross_budget_passed"] = (
                shared_gates and row["answer_by_question_budget"]["gate"]
            )
    return report


def answer_report(questions, reviews):
    expected = {q["id"] for q in questions}
    if set(reviews) != expected:
        raise ValueError(
            "each frozen question needs a final answer review, including failure"
        )
    scores = collections.Counter()
    bad = []
    required_flags = (
        "wrong_person",
        "unmarked_inference",
        "stale_reference",
        "unverified_claim",
    )
    for q in questions:
        row = reviews[q["id"]]
        if not isinstance(row.get("reviewer"), str) or not row["reviewer"].strip():
            raise ValueError("missing reviewer for " + q["id"])
        if any(
            type(row.get(k)) is not bool
            for k in (
                *required_flags,
                "answered_with_support",
                "explicit_library_gap",
                "uses_both_episodes",
            )
        ):
            raise ValueError("incomplete judgment for " + q["id"])
        if any(row[k] for k in required_flags):
            bad.append(q["id"])
        if q["category"] == "gap":
            scores["abstentions"] += row["explicit_library_gap"]
        else:
            scores["grounded"] += row["answered_with_support"]
        if q["category"] == "cross":
            scores["cross_used"] += (
                row["answered_with_support"] and row["uses_both_episodes"]
            )
    return {
        "counts": dict(scores),
        "trust_failures": bad,
        "gates": {
            "grounded": scores["grounded"] >= 28,
            "cross_used": scores["cross_used"] >= 6,
            "abstentions": scores["abstentions"] == 8,
            "trust": not bad,
        },
    }


def cross_episode_joint(questions, ranks, reviews):
    """Cross-episode verdicts need the same question to clear both steps.

    Candidate recall and answer quality are reported separately elsewhere.
    This table aligns both by question for one snapshot, arm and round, so
    six found questions plus six answered questions cannot hide that only
    four questions cleared both. Missing records stay failures in the
    fixed denominator; records from another version or round cannot be
    stitched in.
    """
    rows = []
    counts = collections.Counter()
    for q in questions:
        if q["category"] != "cross":
            continue
        rank = ranks.get(q["id"]) or {}
        review = reviews.get(q["id"]) or {}
        reasons = []
        found = bool(rank.get("hit"))
        if not found:
            reasons.append(
                "required_episode_quote_missing_from_top_10"
                + ("; search error recorded" if rank.get("search_error") else "")
            )
        if not review:
            answered = False
            reasons.append("missing_answer_review")
        else:
            answered = bool(
                review.get("answered_with_support")
                and review.get("uses_both_episodes")
            )
            if not review.get("answered_with_support"):
                reasons.append("answer_not_supported_with_evidence")
            elif not review.get("uses_both_episodes"):
                reasons.append("answer_did_not_use_both_episodes")
        joint = found and answered
        counts["found_both_in_top_10"] += found
        counts["answered_with_both_episodes"] += answered
        counts["joint_success"] += joint
        rows.append(
            {
                "question": q["id"],
                "found_both_in_top_10": found,
                "answered_with_both_episodes": answered,
                "joint_success": joint,
                "failure_reasons": reasons,
            }
        )
    denominator = len(rows)
    return {
        "questions": rows,
        "denominator": denominator,
        "counts": dict(counts),
        "failed_questions": sorted(
            r["question"] for r in rows if not r["joint_success"]
        ),
        "gate": denominator == 8
        and counts["found_both_in_top_10"] >= 6
        and counts["answered_with_both_episodes"] >= 6
        and counts["joint_success"] >= 6,
    }


def apply_equivalents(questions, decisions):
    by_id = {q["id"]: q for q in questions}
    for decision in decisions:
        q = by_id[decision["id"]]
        if type(decision.get("group")) is not int or not 0 <= decision["group"] < len(
            q["required_groups"]
        ):
            raise ValueError("unknown reference group")
        group = q["required_groups"][decision["group"]]
        ref = decision["source"]
        if not decision.get("reviewer") or not decision.get("reason"):
            raise ValueError("equivalence requires a recorded human decision")
        if ref["person_id"] != q["person_id"] or (
            q["category"] == "cross"
            and ref["episode_id"] not in {r["episode_id"] for r in group}
        ):
            raise ValueError("equivalence cannot change speaker or comparison episode")
        if source_key(ref) not in {source_key(r) for r in group}:
            group.append(ref)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--questions", type=Path, required=True)
    parser.add_argument("--baseline", type=Path, required=True)
    parser.add_argument(
        "--auxiliary-baseline",
        type=Path,
        help="original ranker with only its SQLite parameter limit fixed",
    )
    parser.add_argument("--candidate", type=Path)
    parser.add_argument("--timings", type=Path)
    parser.add_argument("--schedule", type=Path)
    parser.add_argument(
        "--background-events",
        type=Path,
        help="actual feed and transcript work intervals, in JSONL",
    )
    parser.add_argument("--answer-reviews", type=Path)
    parser.add_argument("--frame-reviews", type=Path)
    parser.add_argument(
        "--legacy-frame-reviews",
        type=Path,
        help="recalculate recorded first-answer waits under the recorded "
        "painted rule and the visible rule, reported separately from new samples",
    )
    parser.add_argument("--equivalents", type=Path)
    args = parser.parse_args()
    questions = json.loads(args.questions.read_text())
    if (
        collections.Counter(q["category"] for q in questions) != SIZES
        or len({q["id"] for q in questions}) != 40
    ):
        raise ValueError("frozen suite must contain 10/14/8/8 unique questions")
    if args.legacy_frame_reviews and not args.timings:
        parser.error("--legacy-frame-reviews needs --timings")
    if args.equivalents:
        apply_equivalents(questions, json.loads(args.equivalents.read_text()))
    original_rows = read_rows(args.baseline)
    base, old = rank(questions, original_rows)
    arm_ranks = {"A": old}
    report = {
        "A": {
            "counts": base,
            "ranks": old,
            "submitted_sizes": candidate_volume(original_rows),
        }
    }
    if args.auxiliary_baseline:
        aux_rows = read_rows(args.auxiliary_baseline)
        counts, ranks = rank(questions, aux_rows)
        arm_ranks["A_aux"] = ranks
        report["A_aux"] = {
            "counts": counts,
            "ranks": ranks,
            "submitted_sizes": candidate_volume(aux_rows),
        }
    if args.candidate:
        candidate_rows = read_rows(args.candidate)
        new, current = rank(questions, candidate_rows)
        arm_ranks["B"] = current
        # Preserve the real arms, then show how much survives when B sees at
        # most the number of passages the old version supplied on each question.
        capped = {
            key: {
                **row,
                "hits": (row.get("hits") or [])[
                    : len(original_rows[key].get("hits") or [])
                ],
            }
            for key, row in candidate_rows.items()
        }
        lost = [
            q["id"]
            for q in questions
            if q["category"] == "exact"
            and old[q["id"]]["hit"]
            and not current[q["id"]]["hit"]
        ]
        paraphrase_minimum = max(12, min(14, base.get("para", 0) + 2))
        report["B"] = {
            "submitted_sizes": candidate_volume(candidate_rows),
            "counts_at_original_candidate_volume": rank(questions, capped)[0],
            "counts": new,
            "ranks": current,
            "lost_exact": lost,
            "paraphrase_minimum": paraphrase_minimum,
            "candidate_gates": {
                "exact": new.get("exact", 0) >= 9 and not lost,
                "para": new.get("para", 0) >= paraphrase_minimum,
                "cross": new.get("cross", 0) >= 6,
            },
        }
    if args.answer_reviews:
        reviews_by_arm = json.loads(args.answer_reviews.read_text())
        report["answer_reviews"] = {}
        for arm, rows in reviews_by_arm.items():
            scored = answer_report(questions, rows)
            if arm in arm_ranks:
                scored["cross_episode_joint"] = cross_episode_joint(
                    questions, arm_ranks[arm], rows
                )
            report["answer_reviews"][arm] = scored
    if args.timings:
        observations = [
            json.loads(line)
            for line in args.timings.read_text().splitlines()
            if line.strip()
        ]
        schedule = json.loads(args.schedule.read_text()) if args.schedule else None
        categories = {q["id"]: q["category"] for q in questions}
        if args.frame_reviews:
            apply_frame_reviews(
                observations, json.loads(args.frame_reviews.read_text())
            )
        if args.legacy_frame_reviews:
            report["legacy_first_answer_recalculation"] = (
                first_answer_recalculation(
                    observations,
                    json.loads(args.legacy_frame_reviews.read_text()),
                    categories,
                    schedule,
                )
            )
        report["preview_reference_alignment"] = preview_reference_report(
            questions, observations
        )
        report["relevant_quote_waits"] = relevant_quote_waits(questions, observations)
        report["timings"] = timing_report(
            observations,
            schedule,
            [
                json.loads(line)
                for line in args.background_events.read_text().splitlines()
                if line.strip()
            ]
            if args.background_events
            else [],
            question_categories=categories,
        )
    print(json.dumps(report, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
