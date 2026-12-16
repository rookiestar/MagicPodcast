import unittest
from unittest.mock import Mock

from plan_guard import check


class PlanGuardTests(unittest.TestCase):
    reference = dict(plan="prolite", reset=1000, balance="2")

    @staticmethod
    def sample(percent=21, balance="2"):
        return (dict(type="chatgpt", planType="prolite"),
                dict(primary=dict(usedPercent=percent, windowDurationMins=10080, resetsAt=1001),
                     credits=dict(balance=balance)))

    def test_missing_then_fresh(self):
        for first in [TimeoutError(), (self.sample()[0], {})]:
            reader = Mock(side_effect=[first, self.sample()])
            self.assertEqual(check(self.reference, reader), ("rechecked", 21))
            self.assertEqual(reader.call_count, 2)

    def test_unreadable_stops(self):
        reader = Mock(side_effect=EOFError())
        self.assertEqual(check(self.reference, reader), ("usage_unknown", None))
        self.assertEqual(reader.call_count, 2)

    def test_no_retry_on_known_stop(self):
        for sample, reason in [(self.sample(25), "weekly_limit"),
                               (self.sample(balance="1.99"), "credits_changed"),
                               ((None, {}), "account_changed")]:
            reader = Mock(return_value=sample)
            self.assertEqual(check(self.reference, reader)[0], reason)
            reader.assert_called_once()
