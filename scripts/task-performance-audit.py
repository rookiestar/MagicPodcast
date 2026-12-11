#!/usr/bin/env python3
"""Read-only workflow and processing timings with IDs and counts only."""
import argparse
from collections import Counter, defaultdict
from datetime import datetime
import json
import math
from pathlib import Path
import re
import sqlite3
import statistics


def distribution(values):
    values = sorted(value for value in values if value is not None)
    if not values:
        return {"samples": 0, "median_ms": None, "p95_ms": None, "max_ms": None}
    return {
        "samples": len(values),
        "median_ms": round(statistics.median(values), 2),
        "p95_ms": round(values[math.ceil(len(values) * .95) - 1], 2),
        "max_ms": round(values[-1], 2),
    }


def elapsed(start, end):
    if not start or not end:
        return None
    value = (datetime.fromisoformat(end) - datetime.fromisoformat(start)).total_seconds()
    return round(value * 1000, 2) if value >= 0 else None


def timing_log(path, kind, key):
    phases = defaultdict(list)
    if path:
        pattern = re.compile(
            rf"\b{kind} timing {key}=(\d+)(?: podcast=\d+)? phase=([a-z_]+) ms=(\d+)\b"
        )
        with open(path, errors="replace") as stream:
            for line in stream:
                match = pattern.search(line)
                if match:
                    identity, phase, ms = match.groups()
                    phases[int(identity)].append((phase, int(ms)))
    return phases


def phase_distributions(phases):
    by_name = defaultdict(list)
    for name, ms in phases:
        by_name[name].append(ms)
    return {name: distribution(values) for name, values in sorted(by_name.items())}


def workflow_details(db, job, phases):
    if job is None:
        return None
    job_id = job["id"]
    scheduled = db.execute(
        "SELECT scheduled_at, started_at FROM scheduler_runs WHERE job_id = ? ORDER BY id DESC LIMIT 1",
        (job_id,),
    ).fetchone()
    attempts = db.execute(
        """SELECT podcast_id, source_type, error_category, is_final_result FROM job_feed_attempts
        WHERE job_id = ? AND deleted_at IS NULL""",
        (job_id,),
    ).fetchall()
    runs = db.execute(
        """SELECT podcast_id, status, episodes_created, processing_time, feed_response_time_ms, feed_source_type
        FROM job_executions WHERE job_id = ? AND deleted_at IS NULL""",
        (job_id,),
    ).fetchall()
    final_by_podcast = {row["podcast_id"]: row["source_type"] for row in attempts if row["is_final_result"]}
    report = db.execute(
        """SELECT id, generated_at, structured_episodes, episodes_count, length(content) AS chars
        FROM reports WHERE job_id = ? AND deleted_at IS NULL""",
        (job_id,),
    ).fetchone()
    output = None
    if report:
        selected = json.loads(report["structured_episodes"] or "[]")
        selected_ids = {row.get("episode_id") for row in selected} - {None}
        found = {
            item[0]
            for item in db.execute(
                "SELECT id FROM episodes WHERE deleted_at IS NULL AND id IN (SELECT json_each.value FROM json_each(?))",
                (json.dumps(sorted(selected_ids)),),
            )
        }
        output = {
            "id": report["id"], "generated_at": report["generated_at"], "body_present": bool(report["chars"]),
            "reported_count": report["episodes_count"], "selected": len(selected),
            "distinct_selected": len(selected_ids), "still_in_library": len(found),
        }
    return {
        "job_id": job_id, "trigger": job["triggered_by"], "outcome": job["status"],
        "started_at": job["start_time"], "finished_at": job["end_time"],
        "elapsed_ms": elapsed(job["start_time"], job["end_time"]),
        "scheduler_wait_ms": elapsed(scheduled["scheduled_at"], scheduled["started_at"]) if scheduled else None,
        "execution_count": len(runs), "source_attempt_count": len(attempts),
        "source_attempts": dict(Counter(f'{row["source_type"]}/{row["error_category"] or "none"}' for row in attempts)),
        "execution_outcomes": dict(Counter(row["status"] for row in runs)),
        "execution_sources": dict(Counter(row["feed_source_type"] or "unknown" for row in runs)),
        "final_sources_equal": sum(
            final_by_podcast.get(row["podcast_id"]) == row["feed_source_type"]
            for row in runs if row["podcast_id"] in final_by_podcast
        ),
        "associated_final_sources": sum(row["podcast_id"] in final_by_podcast for row in runs),
        "sum_created": sum(row["episodes_created"] or 0 for row in runs),
        "job_created": job["episodes_created"],
        "per_podcast_elapsed": distribution(row["processing_time"] for row in runs if (row["processing_time"] or 0) > 0),
        "feed_response": distribution(row["feed_response_time_ms"] for row in runs if (row["feed_response_time_ms"] or 0) > 0),
        "timed_phases": phase_distributions(phases.get(job_id, [])),
        "report": output,
    }


def processing_details(db, run, phases):
    if run is None:
        return None
    run_id = run["id"]
    events = db.execute(
        """SELECT occurred_at, step, kind, attempt, error_code FROM processing_run_events
        WHERE run_id = ? ORDER BY occurred_at, id""",
        (run_id,),
    ).fetchall()
    intervals = defaultdict(list)
    for left, right in zip(events, events[1:]):
        intervals[left["step"] or "unspecified"].append(elapsed(left["occurred_at"], right["occurred_at"]))
    outputs = db.execute(
        """SELECT id, is_current, created_at, transcript_sha256, notes_sha256,
            minutes_summary_sha256, transcript_timeline_sha256
        FROM episode_artifact_sets WHERE run_id = ? ORDER BY id""",
        (run_id,),
    ).fetchall()
    checkpoints = db.execute(
        "SELECT adapter, status, state_json FROM processing_checkpoints WHERE run_id = ?",
        (run_id,),
    ).fetchall()
    return {
        "run_id": run_id, "trigger": run["trigger_source"], "schedule_run_id": run["schedule_run_id"],
        "outcome": run["status"], "last_error_code": run["error_code"], "attempt_count": run["attempt_count"],
        "elapsed_ms": elapsed(run["started_at"], run["finished_at"]),
        "source_ready_at": None,
        "event_intervals": {name: distribution(values) for name, values in sorted(intervals.items())},
        "event_counts": dict(Counter(row["kind"] for row in events)),
        "local_calls": phase_distributions(phases.get(run_id, [])),
        "checkpoints": [{
            "adapter": row["adapter"], "status": row["status"],
            "phase": state.get("phase"), "has_uploaded_file": bool(state.get("file_token")),
            "has_remote_minutes": bool(state.get("minute_token")),
        } for row in checkpoints for state in [json.loads(row["state_json"] or "{}")]],
        "artifacts": [{
            "id": row["id"], "current": bool(row["is_current"]), "published_at": row["created_at"],
            "transcript": bool(row["transcript_sha256"]), "notes": bool(row["notes_sha256"]),
            "native_summary": bool(row["minutes_summary_sha256"]),
            "timeline": bool(row["transcript_timeline_sha256"]),
        } for row in outputs],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--db", required=True)
    parser.add_argument("--workflow", type=int, required=True)
    parser.add_argument("--job", type=int)
    parser.add_argument("--run", type=int)
    parser.add_argument("--log")
    options = parser.parse_args()
    database = Path(options.db).resolve(strict=True)
    with sqlite3.connect(database.as_uri() + "?mode=ro", uri=True) as db:
        db.row_factory = sqlite3.Row
        db.execute("PRAGMA query_only = ON")
        db.execute("BEGIN")
        jobs = db.execute(
            """SELECT * FROM jobs WHERE workflow_id = ? AND deleted_at IS NULL
            AND julianday(start_time) >= julianday('now', '-7 days') ORDER BY start_time DESC""",
            (options.workflow,),
        ).fetchall()
        runs = db.execute(
            """SELECT * FROM episode_processing_runs
            WHERE julianday(created_at) >= julianday('now', '-7 days') ORDER BY id DESC"""
        ).fetchall()
        chosen_job = db.execute("SELECT * FROM jobs WHERE id = ? AND workflow_id = ?", (options.job, options.workflow)).fetchone() if options.job is not None else next((row for row in jobs if row["triggered_by"] == "cron"), None)
        chosen_run = db.execute("SELECT * FROM episode_processing_runs WHERE id = ?", (options.run,)).fetchone() if options.run is not None else next(iter(runs), None)
        if (options.job and chosen_job is None) or (options.run and chosen_run is None):
            parser.error("requested job or processing run was not found")
        longest = max((row for row in jobs if elapsed(row["start_time"], row["end_time"]) is not None),
                      key=lambda row: elapsed(row["start_time"], row["end_time"]), default=None)
        workflow_phases = timing_log(options.log, "workflow", "job")
        processing_phases = timing_log(options.log, "processing", "run")
        schedule_cycles = db.execute(
            "SELECT COUNT(*) FROM processing_schedule_runs WHERE julianday(created_at) >= julianday('now', '-7 days')"
        ).fetchone()[0]
        result = {
            "window_days": 7,
            "workflow": {
                "id": options.workflow,
                "outcomes": dict(Counter(row["status"] for row in jobs)),
                "elapsed": distribution(elapsed(row["start_time"], row["end_time"]) for row in jobs),
                "chosen": workflow_details(db, chosen_job, workflow_phases),
                "longest": workflow_details(db, longest, workflow_phases),
            },
            "processing": {
                "schedule_cycles": schedule_cycles,
                "triggers": dict(Counter(row["trigger_source"] for row in runs)),
                "outcomes": dict(Counter(row["status"] for row in runs)),
                "elapsed": distribution(elapsed(row["started_at"], row["finished_at"]) for row in runs),
                "chosen": processing_details(db, chosen_run, processing_phases),
            },
        }
    print(json.dumps(result, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
