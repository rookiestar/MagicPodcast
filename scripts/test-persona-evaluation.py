"""Scoring regressions that could incorrectly declare a failed release acceptable."""

import hashlib
import runpy
import unittest
from pathlib import Path

module = runpy.run_path(str(Path(__file__).with_name("persona-evaluation.py")))


class Evaluation(unittest.TestCase):
    def test_first_answer_budget_uses_frozen_category_and_keeps_missing_rows(self):
        score = module["library_answer_budgets"]
        categories = {"a": "exact", "b": "cross"}
        ordinary = {"question": "a", "actual_path": "library", "effective_answer_ms": 30000}
        cross = dict(ordinary, question="b", effective_answer_ms=40000)
        rows = [ordinary] * 18 + [cross, dict(cross, actual_path="web")]
        result = score(rows, categories)
        self.assertTrue(result["gate"])
        self.assertEqual(19, result["within_budget"])
        self.assertEqual(1, result["by_type"]["cross_episode"]["missing"])
        self.assertFalse(score(rows[:-1], categories)["gate"])
        for change in [{"question": "a"}, {"effective_answer_ms": 40001},
                       {"timeout": True}, {"effective_answer_ms": None}]:
            with self.subTest(change=change):
                self.assertFalse(score(rows[:18] + [dict(cross, **change), rows[-1]], categories)["gate"])

    def test_effective_answer_uses_the_reviewed_painted_text(self):
        attempts = [
            {
                "attempt": "trial",
                "paragraphs": [
                    {"ms": 120, "text": "正在搜索"},
                    {"ms": 950, "text": "回答了问题并引用原文"},
                ],
            }
        ]
        review = {
            "attempt": "trial",
            "status": "supported",
            "reviewer": "test",
            "reason": "已核对判断与引用",
            "paragraph_sha256": "invented",
        }
        with self.assertRaises(ValueError):
            module["apply_frame_reviews"](attempts, [review])
        review["paragraph_sha256"] = hashlib.sha256(
            "回答了问题并引用原文".encode()
        ).hexdigest()
        module["apply_frame_reviews"](attempts, [review])
        self.assertEqual(950, attempts[0]["effective_answer_ms"])
        review["frame_source"] = "viewport_paragraphs"
        with self.assertRaises(ValueError):
            module["apply_frame_reviews"](attempts, [review])
        attempts[0]["viewport_paragraphs"] = [
            {"ms": 1800, "text": "回答了问题并引用原文"}
        ]
        module["apply_frame_reviews"](attempts, [review])
        self.assertEqual(1800, attempts[0]["effective_answer_ms"])


    def test_first_verified_quote_may_still_be_unrelated(self):
        ref = {
            "person_id": 1,
            "episode_id": 2,
            "source_version": "v",
            "fragment_order": 3,
        }
        questions = [{"id": "q", "category": "para", "required_groups": [[ref]]}]
        location = {
            "personId": "1",
            "episodeId": "2",
            "sourceVersion": "v",
            "fragmentOrder": "3",
        }
        row = {
            "arm": "B",
            "question": "q",
            "preview_verified": True,
            "preview_location": location,
        }
        rows = [
            row,
            dict(row, preview_verified=False),
            dict(row, preview_location=dict(location, sourceVersion="old")),
            dict(row, preview_location=dict(location, fragmentOrder="8")),
        ]
        report = module["preview_reference_report"](questions, rows)[0]
        self.assertEqual(
            (4, 3, 1),
            (
                report["attempts"],
                report["verified"],
                report["matches_any_reference_group"],
            ),
        )

    def test_relevant_visible_quote_waits_for_the_second_stage(self):
        question = {
            "id": "q",
            "person_id": 4,
            "required_groups": [
                [
                    {
                        "person_id": 4,
                        "episode_id": 2,
                        "source_version": "v",
                        "fragment_order": 9,
                    }
                ]
            ],
        }
        target = {
            "personId": "4",
            "episodeId": "2",
            "sourceVersion": "v",
            "fragmentOrder": "9",
        }
        row = {
            "question": "q",
            "arm": "B",
            "quotation_frames": [
                {
                    "ms": 80,
                    "verified": True,
                    "location": dict(target, fragmentOrder="1"),
                },
                {"ms": 95, "verified": False, "location": target},
                {"ms": 730, "verified": True, "location": target},
            ],
        }
        report = module["relevant_quote_waits"](
            [question],
            [row, dict(row, quotation_frames=[]), {"question": "q", "arm": "B"}],
        )[0]
        self.assertEqual(
            (report["n"], report["missing"], report["p50_ms"], report["p95_ms"]),
            (2, 1, 730, None),
        )

    def test_failed_attempts_and_relative_paths(self):
        schedule = []
        data = []
        for arm in ("A", "B"):
            for n in range(20):
                trial = {
                    "arm": arm,
                    "attempt": f"{arm}{n}",
                    "device": "desktop",
                    "browser_state": "warm",
                    "model_state": "online",
                    "load": "idle",
                    "expected_path": "library",
                    "question": "q",
                    "direct_evidence_expected": True,
                }
                schedule.append(trial)
                if n < 18 or arm == "A":
                    data.append(
                        dict(
                            trial,
                            source=100,
                            preview_verified=True,
                            effective_answer_ms=900,
                            complete=1000,
                            link_ms=300,
                            link_verified=True,
                            actual_path="library",
                        )
                    )
        before, after = module["timing_report"](data, schedule)
        self.assertTrue(before["source"]["gate"])
        self.assertEqual(after["complete"]["n"], 20)
        self.assertEqual(after["complete"]["missing"], 2)
        self.assertIsNone(after["complete"]["p95_ms"])
        self.assertFalse(after["complete_relative_gate"])
        self.assertFalse(after["speed_gates_passed"])
        for r in data:
            r["actual_path"] = "web"
        self.assertIsNone(
            module["timing_report"](data, schedule)[0]["answer"]["p95_ms"]
        )

    def test_background_label_requires_actual_vector_and_other_work(self):
        start = 1700000000000
        before = {"process_started_at": 10, "backfill_generation": "v1", "backfill_encoded_texts": 0}
        after = {"process_started_at": 10, "backfill_generation": "v1", "backfill_encoded_texts": 8}
        trials = [
            {
                "model_before": before,
                "model_after": after,
                "started_epoch_ms": start + n * 1000,
                "source": 200,
                "link_ms": 300,
            }
            for n in range(20)
        ]
        event = {
            "started": "2023-11-14T22:13:20Z",
            "ended": "2023-11-14T22:13:21Z",
            "ok": True,
        }
        work = [dict(event, kind="feed"), dict(event, kind="transcript")]
        check = module["concurrent_load_evidence"]
        result = check(trials, work)
        self.assertFalse(result["verified"])
        self.assertEqual(result["trials_with_all_three"], 1)
        throughout = [dict(row, ended="2023-11-14T22:13:40Z") for row in work]
        self.assertTrue(check(trials, throughout)["verified"])
        late = [
            dict(r, model_after=dict(after, backfill_progress_epoch_ms=[r["started_epoch_ms"] + 900]))
            for r in trials
        ]
        self.assertFalse(check(late, throughout)["verified"])
        between = dict(work[1], started="2023-11-14T22:13:20.600Z", ended="2023-11-14T22:13:20.800Z")
        self.assertFalse(check(trials, [work[0], between])["verified"])
        # A failure observed on screen still has a measured workload interval.
        failed = [dict(r, source=None, link_ms=None, failure={"ms": 300}) for r in trials]
        self.assertTrue(check(failed, throughout)["verified"])
        failed_late = [dict(r, model_after=dict(after, backfill_progress_epoch_ms=[r["started_epoch_ms"] + 301])) for r in failed]
        self.assertFalse(check(failed_late, throughout)["verified"])
        before_click_only = [dict(r, model_at_submission=after) for r in trials]
        self.assertEqual(check(before_click_only, work)["trials_with_vector_progress"], 0)
        self.assertFalse(check(trials, work[:1])["verified"])
        trials[-1]["model_after"] = before
        self.assertFalse(check(trials, throughout)["verified"])

    def test_finite_percentiles_do_not_prove_same_actual_route(self):
        rows = [
            {"arm": arm, "attempt": f"{arm}{i}", "question": f"q{i}", "device": "desktop",
             "browser_state": "warm", "model_state": "resident", "load": "idle",
             "expected_path": "library", "actual_path": "library", "complete": 1000,
             "direct_evidence_expected": False}
            for arm in ("A", "B") for i in range(22)
        ]
        rows[0]["actual_path"] = "web"
        rows[-1]["actual_path"] = "web"
        row = module["timing_report"](rows)[-1]
        self.assertEqual(row["complete"]["p95_ms"], 1000)
        comparison = row["relative_to"]["A"]
        self.assertIsNone(comparison["gate"])
        self.assertEqual(comparison["matched_actual_path"]["pairs"], 20)
        self.assertTrue(comparison["matched_actual_path"]["gate"])
        rows[1]["actual_path"] = "web"
        self.assertIsNone(module["timing_report"](rows)[-1]["relative_to"]["A"]["matched_actual_path"]["gate"])

    def test_new_equivalents_require_same_episode_and_speaker(self):
        hit = {
            "episode_id": 1,
            "person_id": 3,
            "source_version": "v2",
            "fragment_order": 4,
            "text": "原句",
        }
        qs = [
            {
                "id": "q",
                "category": "cross",
                "person_id": 3,
                "required_groups": [[hit], [dict(hit, episode_id=2)]],
            }
        ]
        decision = {
            "id": "q",
            "group": 0,
            "source": dict(hit, episode_id=2),
            "reviewer": "评阅人",
            "reason": "明确支持所问观点",
        }
        with self.assertRaises(ValueError):
            module["apply_equivalents"](qs, [decision])
        decision["source"] = dict(hit, person_id=7)
        with self.assertRaises(ValueError):
            module["apply_equivalents"](qs, [decision])
        decision["source"] = dict(hit, fragment_order=5, text="同意的等价原话")
        module["apply_equivalents"](qs, [decision])
        run = {"q": {"hits": [decision["source"], dict(hit, episode_id=2)]}}
        self.assertEqual(module["rank"](qs, run)[0], {"cross": 1})

    def test_auxiliary_comparison_never_replaces_an_unavailable_original(self):
        data = [
            {
                "arm": arm,
                "attempt": f"{arm}-{n}",
                "question": "q",
                "device": "desktop",
                "browser_state": "warm",
                "model_state": "normal",
                "load": "idle",
                "expected_path": "library",
                "direct_evidence_expected": False,
                "actual_path": "web" if arm == "A" else "library",
                "complete": 2000 if arm == "B" else 1900,
                "effective_answer_ms": 800,
            }
            for arm in ("A", "A_aux", "B")
            for n in range(20)
        ]
        result = module["timing_report"](data)[-1]
        self.assertIsNone(result["relative_to"]["A"]["gate"])
        self.assertTrue(result["relative_to"]["A_aux"]["gate"])
        self.assertFalse(result["speed_gates_passed"])
        data[21]["question"] = "other"
        self.assertFalse(
            module["timing_report"](data)[-1]["relative_to"]["A_aux"]["comparable"]
        )


if __name__ == "__main__":
    unittest.main()
