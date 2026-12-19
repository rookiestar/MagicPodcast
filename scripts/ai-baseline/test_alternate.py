import unittest
from alternate import alternate


class AlternationTest(unittest.TestCase):
    def test_pair_rotation(self):
        plans = [[], []]
        for version, plan in enumerate(plans):
            for state in ("cold", "warm"):
                for tier in ("quick", "balanced", "deep"):
                    for n in range(1, 13):
                        modes = [(tier, False)]
                        if n <= 6:
                            if tier == "quick":
                                modes.append(("balanced", False))
                            if version:
                                modes.append((tier, True))
                        for profile, fast in modes:
                            plan.append(dict(question=f"{tier[0].upper()}{n:02d}",
                                             profile=profile, browser_state=state, fast=fast,
                                             attempt=f"{version}-{len(plan)}", device="desktop", origin="current"))
        old, new = plans
        rows = alternate(new, old, "old")
        self.assertEqual(len(rows), 204)
        first = {}
        for a, b in zip(rows[:168:2], rows[1:168:2]):
            key = a["question"], a["profile"]
            self.assertEqual(key, (b["question"], b["profile"]))
            self.assertEqual(a["browser_state"], b["browser_state"])
            self.assertNotEqual(a["origin"], b["origin"])
            if key in first:
                self.assertNotEqual(first[key], a["origin"])
            first[key] = a["origin"]
        self.assertEqual(len(first), 42)
        self.assertTrue(all(r["fast"] for r in rows[168:]))
        with self.assertRaises(ValueError):
            alternate(new, old[:-1], "old")
