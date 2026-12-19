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
        ordinary = {"question": "a", "actual_path": "library", "effective_answer_ms": 40000}
        cross = dict(ordinary, question="b", effective_answer_ms=40000)
        rows = [ordinary] * 18 + [cross, dict(cross, actual_path="web")]
        result = score(rows, categories)
        self.assertTrue(result["gate"])
        self.assertEqual(19, result["within_budget"])
        self.assertEqual(1, result["by_type"]["cross_episode"]["missing"])
        self.assertFalse(score(rows[:-1], categories)["gate"])
        for change in [{"effective_answer_ms": 40001},
                       {"timeout": True}, {"effective_answer_ms": None}]:
            with self.subTest(change=change):
                self.assertFalse(score(rows[:18] + [dict(cross, **change), rows[-1]], categories)["gate"])
        # Ordinary questions share the 40 s budget (2026-12-16); 40.001 s misses it.
        # Each frozen category is still reported in its own bucket.
        self.assertEqual(40000, result["by_type"]["ordinary"]["limit_ms"])
        self.assertEqual(18, result["by_type"]["ordinary"]["attempts"])
        self.assertEqual(2, result["by_type"]["cross_episode"]["attempts"])
        late = [dict(ordinary, effective_answer_ms=40001)] + rows[1:]
        self.assertEqual(18, score(late, categories)["within_budget"])

    def test_effective_answer_defaults_to_what_the_reader_could_see(self):
        text = "回答了问题并引用原文"
        attempts = [
            {
                "attempt": "trial",
                "paragraphs": [
                    {"ms": 120, "text": "正在搜索"},
                    {"ms": 950, "text": text},
                ],
                "viewport_paragraphs": [{"ms": 1800, "text": text}],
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
        review["paragraph_sha256"] = hashlib.sha256(text.encode()).hexdigest()
        module["apply_frame_reviews"](attempts, [review])
        self.assertEqual(1800, attempts[0]["effective_answer_ms"])
        self.assertEqual("viewport_paragraphs", attempts[0]["effective_answer_source"])
        self.assertNotIn("effective_answer_gap", attempts[0])
        # A review that names the painted record still cannot time a new
        # sample on layout; only the recorded rule may reproduce that.
        review["frame_source"] = "paragraphs"
        module["apply_frame_reviews"](attempts, [review])
        self.assertEqual(1800, attempts[0]["effective_answer_ms"])
        module["apply_frame_reviews"](attempts, [review], visible_rule=False)
        self.assertEqual(950, attempts[0]["effective_answer_ms"])
        review["frame_source"] = "timeline"
        with self.assertRaises(ValueError):
            module["apply_frame_reviews"](attempts, [review])

    def test_offscreen_painted_text_does_not_stop_the_first_answer_clock(self):
        text = "先完成排版、很久后才进入可见区的正文"
        row = {
            "attempt": "late",
            "question": "q",
            "actual_path": "library",
            "paragraphs": [{"ms": 10, "text": text}],
            "viewport_paragraphs": [{"ms": 35000, "text": text}],
        }
        review = {
            "attempt": "late",
            "status": "supported",
            "reviewer": "评阅人",
            "reason": "该段回答了问题并带有正确出处",
            "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
        }
        module["apply_frame_reviews"]([row], [review])
        self.assertEqual(35000, row["effective_answer_ms"])
        categories = {"q": "exact"}
        score = module["library_answer_budgets"]([row], categories)
        self.assertEqual(1, score["within_budget"])
        self.assertFalse(score["gate"], "a single attempt never satisfies the 20-run gate")
        cross_score = module["library_answer_budgets"]([row], {"q": "cross"})
        self.assertEqual(1, cross_score["within_budget"])
        self.assertEqual(40000, cross_score["by_type"]["cross_episode"]["limit_ms"])
        # Without a confirmed answering paragraph the round stays unproven
        # even though related text was painted in time.
        late_review = dict(review, status="no_supported_answer")
        module["apply_frame_reviews"]([row], [late_review])
        self.assertIsNone(row["effective_answer_ms"])
        self.assertFalse(module["library_answer_budgets"]([row], {"q": "cross"})["gate"])

    def test_layout_only_records_stay_missing_without_falling_back(self):
        text = "只排版、从未可见的正文"
        row = {
            "attempt": "hidden",
            "question": "q",
            "actual_path": "library",
            "paragraphs": [{"ms": 10, "text": text}],
            "viewport_paragraphs": [],
        }
        review = {
            "attempt": "hidden",
            "status": "supported",
            "reviewer": "评阅人",
            "reason": "文字确实存在,但从未进入可见区",
            "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
        }
        module["apply_frame_reviews"]([row], [review])
        self.assertIsNone(row["effective_answer_ms"])
        self.assertEqual("painted_but_never_visible", row["effective_answer_gap"])
        score = module["library_answer_budgets"]([row], {"q": "exact"})
        self.assertEqual(1, score["n"])
        self.assertEqual(0, score["within_budget"])
        self.assertEqual(1, score["by_type"]["ordinary"]["missing"])
        self.assertEqual(
            {"painted_but_never_visible": 1}, score["unproven_visible_gaps"]
        )

    def test_legacy_records_without_visible_frames_mark_a_data_gap(self):
        text = "旧版只录到已排版正文"
        row = {
            "attempt": "legacy",
            "question": "q",
            "actual_path": "library",
            "paragraphs": [{"ms": 24000, "text": text}],
        }
        review = {
            "attempt": "legacy",
            "status": "supported",
            "reviewer": "评阅人",
            "reason": "旧记录没有可见段落可核对",
            "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
        }
        module["apply_frame_reviews"]([row], [review])
        self.assertIsNone(row["effective_answer_ms"])
        self.assertEqual("no_visible_paragraph_record", row["effective_answer_gap"])
        score = module["library_answer_budgets"]([row], {"q": "exact"})
        self.assertEqual(
            {"no_visible_paragraph_record": 1}, score["unproven_visible_gaps"]
        )

    def test_each_round_is_timed_by_its_own_visible_record(self):
        text = "同一句话在两轮里都出现"
        rounds = [
            {
                "attempt": "round1",
                "question": "q",
                "paragraphs": [{"ms": 500, "text": text}],
                "viewport_paragraphs": [{"ms": 20000, "text": text}],
            },
            {
                "attempt": "round2",
                "question": "q",
                "paragraphs": [{"ms": 500, "text": text}],
                "viewport_paragraphs": [{"ms": 35000, "text": text}],
            },
        ]
        reviews = [
            {
                "attempt": "round2",
                "status": "supported",
                "reviewer": "评阅人",
                "reason": "本轮的可段在 35 秒才可见",
                "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
            },
            {
                "attempt": "round1",
                "status": "supported",
                "reviewer": "评阅人",
                "reason": "本轮在 20 秒可见",
                "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
            },
        ]
        module["apply_frame_reviews"](rounds, reviews)
        self.assertEqual(20000, rounds[0]["effective_answer_ms"])
        self.assertEqual(35000, rounds[1]["effective_answer_ms"])
        with self.assertRaises(ValueError):
            module["apply_frame_reviews"](rounds, [reviews[0], dict(reviews[0])])

    def test_round_with_failed_citation_verification_is_not_timed(self):
        text = "回答了问题,但本轮出处校验失败"
        row = {
            "attempt": "bad-citation",
            "question": "q",
            "actual_path": "library",
            "preview_verified": False,
            "paragraphs": [{"ms": 500, "text": text}],
            "viewport_paragraphs": [{"ms": 6000, "text": text}],
        }
        review = {
            "attempt": "bad-citation",
            "status": "supported",
            "reviewer": "评阅人",
            "reason": "段落本身回答了问题",
            "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
        }
        module["apply_frame_reviews"]([row], [review])
        self.assertIsNone(row["effective_answer_ms"])
        self.assertEqual("unverified_citation_in_round", row["effective_answer_gap"])
        score = module["library_answer_budgets"]([row], {"q": "exact"})
        self.assertEqual(
            {"unverified_citation_in_round": 1}, score["unproven_visible_gaps"]
        )
        # The recorded rule still reproduces the historical timing unchanged.
        result = module["first_answer_recalculation"]([row], [review], {"q": "exact"})
        recorded = {r["attempt"]: r for r in result["tables"]["recorded_rule"]["rows"]}
        visible = {r["attempt"]: r for r in result["tables"]["visible_rule"]["rows"]}
        self.assertEqual(500, recorded["bad-citation"]["effective_ms"])
        self.assertIsNone(visible["bad-citation"]["effective_ms"])
        self.assertEqual(
            "unverified_citation_in_round", visible["bad-citation"]["gap"]
        )

    def test_recalculation_separates_recorded_and_visible_rules(self):
        text = "已排版且可见的正文"
        legacy_only = "旧记录里只有排版正文"
        attempts = [
            {
                "attempt": "a-visible",
                "question": "q-exact",
                "actual_path": "library",
                "paragraphs": [{"ms": 900, "text": text}],
                "viewport_paragraphs": [{"ms": 1200, "text": text}],
            },
            {
                "attempt": "b-legacy",
                "question": "q-para",
                "actual_path": "library",
                "paragraphs": [{"ms": 24000, "text": legacy_only}],
            },
            {
                "attempt": "c-failed",
                "question": "q-cross",
                "actual_path": "library",
                "timeout": True,
                "paragraphs": [{"ms": 1000, "text": text}],
                "viewport_paragraphs": [{"ms": 1000, "text": text}],
            },
        ]
        reviews = [
            {
                "attempt": "a-visible",
                "status": "supported",
                "reviewer": "评阅人",
                "reason": "可见且回答问题",
                "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
            },
            {
                "attempt": "b-legacy",
                "status": "supported",
                "reviewer": "评阅人",
                "reason": "当时按已排版正文计时",
                "paragraph_sha256": hashlib.sha256(legacy_only.encode()).hexdigest(),
            },
            {
                "attempt": "c-failed",
                "status": "no_supported_answer",
                "reviewer": "评阅人",
                "reason": "超时,没有可核对的正文",
            },
        ]
        categories = {"q-exact": "exact", "q-para": "para", "q-cross": "cross"}
        result = module["first_answer_recalculation"](attempts, reviews, categories)
        self.assertEqual(
            result, module["first_answer_recalculation"](attempts, reviews, categories)
        )
        recorded = result["tables"]["recorded_rule"]
        visible = result["tables"]["visible_rule"]
        by_attempt = {r["attempt"]: r for r in recorded["rows"]}
        self.assertEqual(900, by_attempt["a-visible"]["effective_ms"])
        self.assertEqual(24000, by_attempt["b-legacy"]["effective_ms"])
        self.assertTrue(by_attempt["c-failed"]["failed"])
        self.assertEqual("no_supported_answer", by_attempt["c-failed"]["gap"])
        self.assertIsNone(by_attempt["c-failed"]["effective_ms"])
        self.assertEqual(
            {"no_supported_answer": 1}, recorded["gaps"]
        )
        visible_by_attempt = {r["attempt"]: r for r in visible["rows"]}
        self.assertEqual(1200, visible_by_attempt["a-visible"]["effective_ms"])
        self.assertIsNone(visible_by_attempt["b-legacy"]["effective_ms"])
        self.assertEqual(
            "no_visible_paragraph_record", visible_by_attempt["b-legacy"]["gap"]
        )
        changed = {c["attempt"]: c for c in result["changed"]}
        self.assertEqual(
            {"attempt": "b-legacy", "recorded_ms": 24000, "visible_ms": None},
            changed["b-legacy"],
        )
        self.assertEqual(
            {"attempt": "a-visible", "recorded_ms": 900, "visible_ms": 1200},
            changed["a-visible"],
        )
        self.assertEqual(["a-visible", "b-legacy"], sorted(changed))
        self.assertEqual(1, recorded["failures"])
        self.assertEqual(2, recorded["timed"])
        self.assertEqual(1, visible["timed"])
        self.assertEqual(
            {"no_supported_answer": 1, "no_visible_paragraph_record": 1},
            visible["gaps"],
        )
        with self.assertRaises(ValueError):
            module["first_answer_recalculation"](
                attempts, [dict(reviews[0]), dict(reviews[0])], categories
            )

    def test_first_answer_recalculation_reports_uniform_budget_unchanged(self):
        # Reviews that already record their frame source are unaffected by the
        # default change: both rules reproduce the same numbers.
        text = "评阅已指定可见来源"
        attempts = [
            {
                "attempt": f"t{n}",
                "question": "q",
                "expected_path": "library",
                "actual_path": "library",
                "paragraphs": [{"ms": 28000, "text": text}],
                "viewport_paragraphs": [{"ms": 29000, "text": text}],
            }
            for n in range(20)
        ]
        reviews = [
            {
                "attempt": f"t{n}",
                "status": "supported",
                "frame_source": "viewport_paragraphs",
                "reviewer": "评阅人",
                "reason": "按可见正文计时",
                "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
            }
            for n in range(20)
        ]
        result = module["first_answer_recalculation"](
            attempts, reviews, {"q": "exact"}
        )
        self.assertEqual([], result["changed"])
        for table in result["tables"].values():
            (cell,) = table["cells"]
            self.assertEqual(29000, cell["answer"]["p50_ms"])
            self.assertTrue(cell["answer"]["gate"])
            self.assertEqual(20, cell["answer_by_question_budget"]["within_budget"])

    def test_recalculation_reproduces_the_original_per_cell_results(self):
        # Legacy records from several cells: the original painted scoring
        # gave each arm and route its own P95, failures included.
        def legacy(arm, n, ms, path="library", **extra):
            text = f"{arm}-{path}-{n}"
            row = {
                "arm": arm, "attempt": f"{arm}-{path}-{n}", "question": "q",
                "device": "desktop", "browser_state": "warm",
                "model_state": "normal", "load": "idle",
                "expected_path": path, "actual_path": path,
                "paragraphs": [{"ms": ms, "text": text}], **extra,
            }
            review = {
                "attempt": row["attempt"], "status": "supported",
                "reviewer": "评阅人", "reason": "旧记录",
                "paragraph_sha256": hashlib.sha256(text.encode()).hexdigest(),
            }
            return row, review

        pairs = [legacy("A", n, 45000) for n in range(20)]
        pairs += [legacy("B", n, 9000, **({"timeout": True} if n == 0 else {})) for n in range(20)]
        pairs += [legacy("B", n, 60000, path="web") for n in range(20)]
        attempts = [row for row, _ in pairs]
        reviews = [review for _, review in pairs]
        result = module["first_answer_recalculation"](attempts, reviews, {"q": "exact"})
        original = [dict(row, effective_answer_ms=row["paragraphs"][0]["ms"]) for row in attempts]
        expected = {
            (c["arm"], c["expected_path"]): c["answer"]
            for c in module["timing_report"](original)
        }
        cells = {
            (c["arm"], c["expected_path"]): c["answer"]
            for c in result["tables"]["recorded_rule"]["cells"]
        }
        self.assertEqual(expected, cells)
        self.assertEqual(
            {("A", "library"): False, ("B", "library"): True, ("B", "web"): True},
            {key: answer["gate"] for key, answer in cells.items()},
        )
        # Without visible records, the visible rule proves no wait at all.
        for cell in result["tables"]["visible_rule"]["cells"]:
            self.assertIsNone(cell["answer"]["p95_ms"])
            self.assertFalse(cell["answer"]["gate"])
        self.assertEqual(
            {"no_visible_paragraph_record": 60},
            result["tables"]["visible_rule"]["gaps"],
        )
        # Scoring copies leaves the caller's records untouched.
        self.assertTrue(all("effective_answer_ms" not in row for row in attempts))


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
        matched = after["relative_to"]["A"]["matched_actual_path"]
        self.assertEqual(18, matched["pairs"])
        self.assertEqual(18, matched["valid_pairs"])
        self.assertEqual(0, matched["failed_pairs"])
        self.assertEqual(2, matched["path_mismatched_pairs"])
        self.assertIsNone(after["relative_to"]["A_aux"]["gate"])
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

    def test_comparison_diagnostics_do_not_invent_a_hit_or_disclose_text(self):
        q = {"required_groups": [[{"episode_id": 1, "source_version": "v1",
                                   "fragment_order": 8, "text": "private"}]]}
        row = {"comparison_requested": True, "coverage": {"comparison": "refined"},
               "diagnostics": {"targets": [1], "model_ms": 8, "ranking_ms": 3},
               "initial": ["1/v1/3"], "rankings": [["2/v1/1", "1/v1/3", "1/v1/8"]]}
        trace = module["comparison_trace"](q, row, [None])
        self.assertEqual(trace["sides"][0], {"initial": None, "final": None,
                                              "outcome": "lost_at_merge",
                                              "supplement": [{"overall": 3, "episode": 2}]})
        self.assertNotIn("private", str(trace))
        row["rankings"] = [["1/v1/3"]]
        stage = module["comparison_trace"](q, row, [None])["sides"][0]
        self.assertEqual(stage["outcome"], "not_returned")
        row["diagnostics"]["targets"] = [2]
        stage = module["comparison_trace"](q, row, [None])["sides"][0]
        self.assertEqual(stage["outcome"], "episode_not_targeted")
        # A wrong episode hint can still retrieve the required utterance.
        row["rankings"] = [["2/v1/1", "1/v1/8"]]
        stage = module["comparison_trace"](q, row, [None])["sides"][0]
        self.assertEqual(stage["outcome"], "lost_at_merge")
        self.assertEqual(stage["supplement"], [{"overall": 2, "episode": 1,
                                                 "other_episode": True}])
        self.assertEqual(module["comparison_trace"](q, row, [6])["sides"][0]["outcome"],
                         "retained")
        row.update(coverage={"semantic_failure": "timeout"}, rankings=None)
        trace = module["comparison_trace"](q, row, [None])
        self.assertEqual(trace["status"], "skipped")
        self.assertEqual(trace["reason"], "timeout")
        self.assertEqual(trace["sides"][0]["supplement"], [])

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
        # The real baseline has no usable in-library group here: its entry
        # stays recorded and undetermined without deciding or blocking speed.
        self.assertIsNone(result["relative_to"]["A"]["gate"])
        self.assertIn("reason", result["relative_to"]["A"])
        self.assertFalse(result["relative_to"]["A"]["comparable"])
        self.assertEqual("undetermined", result["real_baseline_relative_speed"])
        self.assertTrue(result["relative_to"]["A_aux"]["gate"])
        self.assertTrue(result["complete_relative_gate"])
        self.assertTrue(result["speed_gates_passed"])
        data[21]["question"] = "other"
        self.assertFalse(
            module["timing_report"](data)[-1]["relative_to"]["A_aux"]["comparable"]
        )
        self.assertFalse(module["timing_report"](data)[-1]["speed_gates_passed"])


    def timed_library_row(self, arm, n, complete_ms, path="library", **overrides):
        row = {
            "arm": arm,
            "attempt": f"{arm}-{n}",
            "question": "q",
            "device": "desktop",
            "browser_state": "warm",
            "model_state": "normal",
            "load": "idle",
            "expected_path": "library",
            "direct_evidence_expected": True,
            "actual_path": path,
            "source": 800,
            "preview_verified": True,
            "effective_answer_ms": 8000,
            "complete": complete_ms,
            "link_ms": 300,
            "link_verified": True,
        }
        row.update(overrides)
        return row

    def test_in_library_relative_speed_uses_auxiliary_paired_results(self):
        # The real baseline rerouted to web search; the auxiliary baseline and
        # the candidate both completed the library route.
        data = (
            [self.timed_library_row("A", n, 90000, path="web") for n in range(20)]
            + [self.timed_library_row("A_aux", n, 20000) for n in range(20)]
            + [self.timed_library_row("B", n, 15000) for n in range(20)]
        )
        result = module["timing_report"](data)[-1]
        self.assertTrue(result["relative_to"]["A_aux"]["gate"])
        comparison = result["relative_to"]["A_aux"]["matched_actual_path"]
        self.assertEqual(20, comparison["valid_pairs"])
        self.assertEqual(15000, comparison["candidate_p95_ms"])
        self.assertEqual(20000, comparison["baseline_p95_ms"])
        self.assertIsNone(result["relative_to"]["A"]["gate"])
        self.assertIn("reason", result["relative_to"]["A"])
        self.assertEqual(0, result["relative_to"]["A"]["matched_actual_path"]["valid_pairs"])
        self.assertEqual(20, result["relative_to"]["A"]["matched_actual_path"]["path_mismatched_pairs"])
        self.assertTrue(result["complete_relative_gate"])
        self.assertEqual("undetermined", result["real_baseline_relative_speed"])
        self.assertTrue(result["speed_gates_passed"])

    def test_slower_than_auxiliary_baseline_fails_even_when_old_version_was_slower(self):
        # The real old version finished in 25 s, the auxiliary one in 10 s, the
        # candidate in 15 s: faster than the real baseline, but 1.5x the
        # auxiliary one that actually defines the in-library comparison.
        data = (
            [self.timed_library_row("A", n, 25000) for n in range(20)]
            + [self.timed_library_row("A_aux", n, 10000) for n in range(20)]
            + [self.timed_library_row("B", n, 15000) for n in range(20)]
        )
        result = module["timing_report"](data)[-1]
        self.assertTrue(result["relative_to"]["A"]["matched_actual_path"]["gate"])
        self.assertFalse(result["relative_to"]["A_aux"]["gate"])
        self.assertFalse(result["complete_relative_gate"])
        self.assertFalse(result["speed_gates_passed"])

    def test_relative_gate_boundary_is_inclusive_at_exactly_one_point_one(self):
        for complete_ms, expected in ((22000, True), (22001, False)):
            with self.subTest(complete_ms=complete_ms):
                data = (
                    [self.timed_library_row("A_aux", n, 20000) for n in range(20)]
                    + [self.timed_library_row("B", n, complete_ms) for n in range(20)]
                )
                result = module["timing_report"](data)[-1]
                self.assertIs(expected, result["complete_relative_gate"])

    def test_nineteen_valid_pairs_leave_relative_speed_undetermined(self):
        baseline = [self.timed_library_row("A_aux", n, 20000) for n in range(20)]
        baseline[19]["timeout"] = True
        baseline[19]["complete"] = None
        data = baseline + [self.timed_library_row("B", n, 15000) for n in range(20)]
        result = module["timing_report"](data)[-1]
        self.assertEqual(19, result["relative_to"]["A_aux"]["matched_actual_path"]["valid_pairs"])
        self.assertIsNone(result["relative_to"]["A_aux"]["gate"])
        self.assertFalse(result["complete_relative_gate"])
        self.assertFalse(result["speed_gates_passed"])

    def test_mismatched_baseline_questions_cannot_pad_the_pairs(self):
        baseline = [self.timed_library_row("A_aux", n, 20000) for n in range(20)]
        baseline[0]["question"] = "other"
        data = baseline + [self.timed_library_row("B", n, 15000) for n in range(20)]
        result = module["timing_report"](data)[-1]
        self.assertEqual(19, result["relative_to"]["A_aux"]["matched_actual_path"]["valid_pairs"])
        self.assertEqual(1, result["relative_to"]["A_aux"]["matched_actual_path"]["unmatched_new_attempts"])
        self.assertFalse(result["speed_gates_passed"])

    def test_cross_budget_verdict_is_not_blocked_by_the_uniform_answer_p95(self):
        questions = [f"o{n}" for n in range(18)] + ["c0", "c1"]
        categories = {q: "cross" if q.startswith("c") else "exact" for q in questions}
        data = [
            self.timed_library_row(
                arm, n, 20000 if arm == "A_aux" else 15000, question=q,
                effective_answer_ms=35000 if q.startswith("c") else 8000,
            )
            for arm in ("A_aux", "B")
            for n, q in enumerate(questions)
        ]
        result = module["timing_report"](data, question_categories=categories)[-1]
        self.assertFalse(result["answer"]["gate"])
        self.assertTrue(result["answer_by_question_budget"]["gate"])
        self.assertTrue(result["complete_relative_gate"])
        self.assertFalse(result["speed_gates_passed"])
        self.assertTrue(result["speed_gates_with_cross_budget_passed"])
        # One late cross answer still leaves ⌈0.95 × 20⌉ = 19 within budget;
        # a second one fails the typed verdict.
        late = [r for r in data if r["arm"] == "B" and r["question"].startswith("c")]
        late[0]["effective_answer_ms"] = 40001
        result = module["timing_report"](data, question_categories=categories)[-1]
        self.assertTrue(result["speed_gates_with_cross_budget_passed"])
        late[1]["effective_answer_ms"] = 40001
        result = module["timing_report"](data, question_categories=categories)[-1]
        self.assertFalse(result["speed_gates_with_cross_budget_passed"])

    def test_web_route_is_judged_by_absolute_deadlines_alone(self):
        def web_row(arm, n, answer_ms, complete_ms):
            return self.timed_library_row(
                arm, n, complete_ms, path="web",
                expected_path="web", effective_answer_ms=answer_ms,
            )

        passing = [web_row("B", n, 50000, 50000) for n in range(20)]
        result = module["timing_report"](passing)[-1]
        self.assertIsNone(result["complete_relative_gate"])
        self.assertEqual("undetermined", result["real_baseline_relative_speed"])
        self.assertTrue(result["speed_gates_passed"])
        for field, over in (("effective_answer_ms", 90001), ("complete", 120001)):
            with self.subTest(field=field):
                data = [web_row("B", n, over if field == "effective_answer_ms" else 50000,
                                over if field == "complete" else 50000) for n in range(20)]
                self.assertFalse(module["timing_report"](data)[-1]["speed_gates_passed"])

    def cross_questions(self):
        def hit(episode, order):
            return {
                "person_id": 3,
                "episode_id": episode,
                "source_version": "v",
                "fragment_order": order,
                "text": "原话",
            }

        return [
            {
                "id": f"c{i}",
                "category": "cross",
                "person_id": 3,
                "required_groups": [[hit(1, i)], [hit(2, i)]],
            }
            for i in range(1, 9)
        ]

    @staticmethod
    def joint_reviews(questions, answered):
        return {
            q["id"]: {
                "answered_with_support": q["id"] in answered,
                "uses_both_episodes": q["id"] in answered,
                "reviewer": "评阅人",
            }
            for q in questions
        }

    def test_cross_joint_requires_both_steps_on_the_same_question(self):
        questions = self.cross_questions()
        found = {f"c{i}" for i in range(1, 7)}
        answered = {f"c{i}" for i in range(3, 9)}
        ranks = {q["id"]: {"hit": q["id"] in found, "search_error": False} for q in questions}
        reviews = self.joint_reviews(questions, answered)
        result = module["cross_episode_joint"](questions, ranks, reviews)
        self.assertEqual(8, result["denominator"])
        self.assertEqual(
            {
                "found_both_in_top_10": 6,
                "answered_with_both_episodes": 6,
                "joint_success": 4,
            },
            result["counts"],
        )
        self.assertEqual(["c1", "c2", "c7", "c8"], result["failed_questions"])
        self.assertFalse(result["gate"])
        for qid, reasons in (
            ("c1", ["answer_not_supported_with_evidence"]),
            ("c2", ["answer_not_supported_with_evidence"]),
            ("c7", ["required_episode_quote_missing_from_top_10"]),
            ("c8", ["required_episode_quote_missing_from_top_10"]),
        ):
            row = next(r for r in result["questions"] if r["question"] == qid)
            self.assertEqual(reasons, row["failure_reasons"], qid)
        # Reversing the input order must not change the verdict.
        reversed_result = module["cross_episode_joint"](
            questions[::-1], ranks, reviews
        )
        self.assertEqual(result["counts"], reversed_result["counts"])
        self.assertEqual(result["failed_questions"], reversed_result["failed_questions"])
        # Joint success exactly at six passes even when the later questions fail.
        ranks["c7"]["hit"] = True
        ranks["c8"]["hit"] = True
        reviews = self.joint_reviews(questions, found)
        result = module["cross_episode_joint"](questions, ranks, reviews)
        self.assertEqual(6, result["counts"]["joint_success"])
        self.assertTrue(result["gate"])

    def test_cross_joint_counts_missing_records_as_failures(self):
        questions = self.cross_questions()
        ranks = {q["id"]: {"hit": True, "search_error": False} for q in questions}
        reviews = self.joint_reviews(questions, {q["id"] for q in questions})
        del reviews["c8"]
        result = module["cross_episode_joint"](questions, ranks, reviews)
        self.assertEqual(8, result["denominator"])
        self.assertEqual(
            {"found_both_in_top_10": 8, "answered_with_both_episodes": 7, "joint_success": 7},
            result["counts"],
        )
        self.assertEqual(["c8"], result["failed_questions"])
        self.assertTrue(result["gate"])
        # Enough missing reviews drop the joint count below six.
        reviews = self.joint_reviews(questions, {q["id"] for q in questions})
        for missing in ("c6", "c7", "c8"):
            del reviews[missing]
        result = module["cross_episode_joint"](questions, ranks, reviews)
        self.assertEqual(
            {"found_both_in_top_10": 8, "answered_with_both_episodes": 5, "joint_success": 5},
            result["counts"],
        )
        self.assertEqual(["c6", "c7", "c8"], result["failed_questions"])
        self.assertFalse(result["gate"])
        # Search errors on the candidate side also count against the joint.
        empty_search = dict(ranks)
        for qid in ("c3", "c4", "c5"):
            empty_search[qid] = {"hit": False, "search_error": qid == "c3"}
        reviews = self.joint_reviews(questions, {q["id"] for q in questions})
        result = module["cross_episode_joint"](questions, empty_search, reviews)
        row = next(r for r in result["questions"] if r["question"] == "c3")
        self.assertIn("search error recorded", row["failure_reasons"][0])
        self.assertEqual(
            {"found_both_in_top_10": 5, "answered_with_both_episodes": 8, "joint_success": 5},
            result["counts"],
        )
        self.assertFalse(result["gate"])

    def test_other_category_gates_are_unchanged_by_the_cross_joint(self):
        exact = lambda i: {
            "id": f"e{i}",
            "category": "exact",
            "person_id": 1,
            "required_groups": [[{
                "person_id": 1, "episode_id": 1, "source_version": "v",
                "fragment_order": i, "text": "原话",
            }]],
        }
        para = lambda i: {
            "id": f"p{i}",
            "category": "para",
            "person_id": 1,
            "required_groups": [[{
                "person_id": 1, "episode_id": 2, "source_version": "v",
                "fragment_order": i, "text": "原话",
            }]],
        }
        questions = (
            [exact(i) for i in range(10)]
            + [para(i) for i in range(14)]
            + self.cross_questions()
            + [
                {
                    "id": f"g{i}",
                    "category": "gap",
                    "person_id": 1,
                    "required_groups": [],
                }
                for i in range(8)
            ]
        )
        hit_everywhere = {
            q["id"]: {"hits": [r for g in q["required_groups"] for r in g]}
            for q in questions
        }
        counts, ranks = module["rank"](questions, hit_everywhere)
        self.assertEqual({"exact": 10, "para": 14, "cross": 8}, counts)
        reviews = {}
        for q in questions:
            gap = q["category"] == "gap"
            reviews[q["id"]] = {
                "wrong_person": False,
                "unmarked_inference": False,
                "stale_reference": False,
                "unverified_claim": False,
                "answered_with_support": not gap,
                "explicit_library_gap": gap,
                "uses_both_episodes": q["category"] == "cross",
                "reviewer": "评阅人",
            }
        report = module["answer_report"](questions, reviews)
        self.assertTrue(report["gates"]["grounded"])
        self.assertTrue(report["gates"]["cross_used"])
        self.assertTrue(report["gates"]["abstentions"])
        self.assertTrue(report["gates"]["trust"])
        joint = module["cross_episode_joint"](questions, ranks, reviews)
        self.assertTrue(joint["gate"])
        self.assertEqual(
            {"found_both_in_top_10": 8, "answered_with_both_episodes": 8, "joint_success": 8},
            joint["counts"],
        )
        # Three cross answers that stop citing both episodes pull the joint
        # count below six; the grounded and abstention counts keep their own
        # thresholds and stay untouched.
        for qid in ("c6", "c7", "c8"):
            reviews[qid]["uses_both_episodes"] = False
            reviews[qid]["answered_with_support"] = False
        report = module["answer_report"](questions, reviews)
        joint = module["cross_episode_joint"](questions, ranks, reviews)
        self.assertEqual(
            {"found_both_in_top_10": 8, "answered_with_both_episodes": 5, "joint_success": 5},
            joint["counts"],
        )
        self.assertFalse(joint["gate"])
        self.assertTrue(report["gates"]["grounded"])
        self.assertTrue(report["gates"]["abstentions"])
        with self.assertRaises(ValueError):
            module["answer_report"](questions, {
                qid: row for qid, row in reviews.items() if qid != "e0"
            })


if __name__ == "__main__":
    unittest.main()
