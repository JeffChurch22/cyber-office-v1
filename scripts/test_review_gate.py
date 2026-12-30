#!/usr/bin/env python3
"""Unit tests for scripts/review_gate.py."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import review_gate as rg  # noqa: E402


def make_review(login: str, state: str, commit_id: str, ts: datetime, review_id: int = 1) -> dict:
    return {
        "id": review_id,
        "user": {"login": login},
        "state": state,
        "commit_id": commit_id,
        "submitted_at": ts.isoformat().replace("+00:00", "Z"),
        "html_url": f"https://github.com/JeffChurch22/cyber-office-v1/pull/1#pullrequestreview-{review_id}",
    }


class ReviewGateTests(unittest.TestCase):
    def setUp(self) -> None:
        self.sha = "abc1234567890"
        self.old_sha = "0000000000000"
        self.pushed = datetime(2026, 12, 29, 12, 0, tzinfo=timezone.utc)

    def test_waiting_for_both_when_only_one_reviewer_submitted(self) -> None:
        reviews = [make_review("griffin-cyber-office[bot]", "CHANGES_REQUESTED", self.sha, self.pushed + timedelta(minutes=10))]
        res = rg.evaluate_pr_state(45, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30))
        self.assertEqual(res["state"], "WAITING_FOR_BOTH")
        self.assertEqual(res["missing_reviewers"], ["shaggy-cyber-office[bot]"])

    def test_stale_reviews_on_old_sha_do_not_count(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.old_sha, self.pushed - timedelta(hours=1)),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.old_sha, self.pushed - timedelta(hours=1)),
        ]
        res = rg.evaluate_pr_state(45, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=20))
        self.assertEqual(res["state"], "WAITING_FOR_BOTH")
        self.assertEqual(len(res["missing_reviewers"]), 2)

    def test_stale_alert_after_two_hours_and_deduplicated(self) -> None:
        reviews = [make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=15))]
        res = rg.evaluate_pr_state(48, self.sha, self.pushed, reviews, now=self.pushed + timedelta(hours=2, minutes=1))
        self.assertEqual(res["state"], "STALE_ALERT")
        self.assertEqual(res["missing_reviewers"], ["shaggy-cyber-office[bot]"])

        first = rg.filter_new_alerts([res], set())
        self.assertEqual(len(first), 1)
        second = rg.filter_new_alerts([res], {res["alert_key"]})
        self.assertEqual(second, [])

    def test_ready_to_fix_batches_both_reviewers(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "CHANGES_REQUESTED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=20), 2),
        ]
        res = rg.evaluate_pr_state(45, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=25), loop_count=3)
        self.assertEqual(res["state"], "READY_TO_FIX")
        self.assertEqual(res["loop_count"], 3)

    def test_escalates_at_max_loops_ten(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "CHANGES_REQUESTED", self.sha, self.pushed + timedelta(minutes=20), 2),
        ]
        res = rg.evaluate_pr_state(45, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=25), loop_count=10)
        self.assertEqual(res["state"], "ESCALATE_MAX_LOOPS")

    def test_ready_to_merge_requires_both_approved_qa_and_writeup(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=20), 2),
        ]
        missing_qa = rg.evaluate_pr_state(45, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=False, writeup_posted=True)
        self.assertEqual(missing_qa["state"], "WAITING_FOR_QA_OR_WRITEUP")

        ready = rg.evaluate_pr_state(45, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=True, writeup_posted=True)
        self.assertEqual(ready["state"], "READY_TO_MERGE")

    def test_latest_review_wins_per_reviewer(self) -> None:
        reviews = [
            make_review("shaggy-cyber-office[bot]", "CHANGES_REQUESTED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=25), 2),
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=15), 3),
        ]
        res = rg.evaluate_pr_state(45, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=True, writeup_posted=True)
        self.assertEqual(res["state"], "READY_TO_MERGE")

    def test_unwrap_broker_response_handles_envelope_and_raw(self) -> None:
        wrapped = {"status": 200, "body": [{"number": 45}]}
        self.assertEqual(rg.unwrap_broker_response(wrapped), [{"number": 45}])
        raw = [{"number": 48}]
        self.assertEqual(rg.unwrap_broker_response(raw), raw)

    def test_alert_state_roundtrip(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            state_file = Path(tmp) / "alerts.json"
            rg.save_alert_state(state_file, {"45:abc", "48:def"})
            loaded = rg.load_alert_state(state_file)
            self.assertEqual(loaded, {"45:abc", "48:def"})
            self.assertEqual(json.loads(state_file.read_text(encoding="utf-8"))["alerted_keys"], ["45:abc", "48:def"])


if __name__ == "__main__":
    unittest.main()
