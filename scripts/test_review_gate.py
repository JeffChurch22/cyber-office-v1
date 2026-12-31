#!/usr/bin/env python3
"""Unit tests for scripts/review_gate.py."""

from __future__ import annotations

import argparse
import json
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import review_gate as rg  # noqa: E402


def make_review(login: str, state: str, commit_id: str, ts: datetime | None, review_id: int = 1) -> dict:
    return {
        "id": review_id,
        "user": {"login": login},
        "state": state,
        "commit_id": commit_id,
        "submitted_at": ts.isoformat().replace("+00:00", "Z") if ts is not None else "",
        "html_url": f"https://github.com/JeffChurch22/cyber-office-v1/pull/1#pullrequestreview-{review_id}",
    }


def make_comment(body: str, login: str = "co-backend-lead[bot]", ts: datetime | None = None) -> dict:
    return {
        "body": body,
        "user": {"login": login},
        "created_at": (ts or datetime(2026, 12, 29, 12, 30, tzinfo=timezone.utc)).isoformat().replace("+00:00", "Z"),
    }


def valid_writeup_body(sha: str) -> str:
    return (
        f"## Results Write-Up (`{sha}`)\n\n"
        "### What changed\n"
        "- Updated scripts/review_gate.py.\n\n"
        "### Code review outcomes\n"
        "- Fixed all blocking findings from Griffin and Shaggy.\n\n"
        "### Final test results\n"
        "- `python -m unittest scripts/test_review_gate.py -v`: PASS.\n"
    )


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

    def test_commented_review_does_not_hide_changes_requested_or_approval(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "CHANGES_REQUESTED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("griffin-cyber-office[bot]", "COMMENTED", self.sha, self.pushed + timedelta(minutes=20), 2),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=25), 3),
        ]
        res = rg.evaluate_pr_state(50, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30))
        self.assertEqual(res["state"], "READY_TO_FIX")

        reviews_approved = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("griffin-cyber-office[bot]", "COMMENTED", self.sha, self.pushed + timedelta(minutes=20), 2),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=25), 3),
        ]
        res_ok = rg.evaluate_pr_state(
            50, self.sha, self.pushed, reviews_approved, now=self.pushed + timedelta(minutes=30), qa_passed=True, writeup_posted=True
        )
        self.assertEqual(res_ok["state"], "READY_TO_MERGE")

    def test_comment_only_or_dismissed_review_still_goes_stale(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "COMMENTED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "DISMISSED", self.sha, self.pushed + timedelta(minutes=15), 2),
        ]
        res = rg.evaluate_pr_state(50, self.sha, self.pushed, reviews, now=self.pushed + timedelta(hours=2, minutes=5))
        self.assertEqual(res["state"], "STALE_ALERT")
        self.assertEqual(res["missing_reviewers"], ["griffin-cyber-office[bot]", "shaggy-cyber-office[bot]"])

    def test_missing_submitted_at_on_second_review_does_not_crash(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("griffin-cyber-office[bot]", "CHANGES_REQUESTED", self.sha, None, 2),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=20), 3),
        ]
        res = rg.evaluate_pr_state(
            50, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=True, writeup_posted=True
        )
        self.assertEqual(res["state"], "READY_TO_MERGE")

    def test_non_required_reviewer_changes_requested_blocks_merge(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=15), 2),
            make_review("JeffChurch22", "CHANGES_REQUESTED", self.sha, self.pushed + timedelta(minutes=20), 3),
        ]
        res = rg.evaluate_pr_state(
            50, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=True, writeup_posted=True
        )
        self.assertNotEqual(res["state"], "READY_TO_MERGE")
        self.assertEqual(res["state"], "READY_TO_FIX")

    def test_unresolved_threads_block_merge(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=15), 2),
        ]
        res = rg.evaluate_pr_state(
            50,
            self.sha,
            self.pushed,
            reviews,
            now=self.pushed + timedelta(minutes=30),
            qa_passed=True,
            writeup_posted=True,
            unresolved_threads=2,
        )
        self.assertNotEqual(res["state"], "READY_TO_MERGE")
        self.assertEqual(res["unresolved_threads"], 2)

    def test_max_loops_escalates_when_both_approved_and_qa_not_passed(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=15), 2),
        ]
        res = rg.evaluate_pr_state(
            50, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=False, writeup_posted=True, loop_count=10
        )
        self.assertEqual(res["state"], "ESCALATE_MAX_LOOPS")

    def test_has_results_writeup_requires_heading_sha_and_sections(self) -> None:
        reminder = [make_comment("Please post the Results Write-Up later.")]
        self.assertFalse(rg.has_results_writeup(reminder, head_sha=self.sha))

        stale_sha = [make_comment(valid_writeup_body(self.old_sha))]
        self.assertFalse(rg.has_results_writeup(stale_sha, head_sha=self.sha))

        missing_sections = [make_comment(f"## Results Write-Up ({self.sha})\nJust a quick summary.")]
        self.assertFalse(rg.has_results_writeup(missing_sections, head_sha=self.sha))

        valid = [make_comment(valid_writeup_body(self.sha))]
        self.assertTrue(rg.has_results_writeup(valid, head_sha=self.sha))

    def test_load_qa_verdicts_provenance_ordering_and_fail_tiebreak(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            vdir = Path(tmp)
            # Non-dict JSON and missing provenance should be ignored safely.
            (vdir / "00_bad.json").write_text("[]", encoding="utf-8")
            (vdir / "01_no_pr.json").write_text(
                json.dumps({"head_sha": self.sha, "verdict": "PASS", "reviewer": "qa", "reviewed_at": "2026-12-30T10:00:00Z"}),
                encoding="utf-8",
            )
            # Conflicting same timestamp: FAIL must win over PASS regardless of filename order.
            (vdir / "a_fail.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "pr_url": "https://github.com/JeffChurch22/cyber-office-v1/pull/50",
                    "verdict": "FAIL",
                    "reviewer": "qa",
                    "reviewed_at": "2026-12-30T12:00:00Z",
                }),
                encoding="utf-8",
            )
            (vdir / "z_pass.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "pr_url": "https://github.com/JeffChurch22/cyber-office-v1/pull/50",
                    "verdict": "PASS",
                    "reviewer": "qa",
                    "reviewed_at": "2026-12-30T12:00:00Z",
                }),
                encoding="utf-8",
            )
            # Different PR with same SHA gets its own PASS entry.
            (vdir / "pr51_pass.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "repo": "JeffChurch22/cyber-office-v1",
                    "pr_number": 51,
                    "verdict": "PASS",
                    "reviewer": "co-qa[bot]",
                    "reviewed_at": "2026-12-30T11:00:00Z",
                }),
                encoding="utf-8",
            )
            verdicts = rg.load_qa_verdicts(vdir)
            self.assertFalse(verdicts[("jeffchurch22/cyber-office-v1", 50, self.sha)])
            self.assertTrue(verdicts[("jeffchurch22/cyber-office-v1", 51, self.sha)])

    def test_non_required_reviewer_changes_requested_on_old_sha_still_blocks_merge(self) -> None:
        reviews = [
            make_review("JeffChurch22", "CHANGES_REQUESTED", self.old_sha, self.pushed - timedelta(hours=1), 1),
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 2),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=15), 3),
        ]
        res = rg.evaluate_pr_state(
            50, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=True, writeup_posted=True
        )
        self.assertEqual(res["state"], "READY_TO_FIX")
        self.assertEqual(res["blocking_reviewers"], ["JeffChurch22"])

        # Cleared once Jeff approves the new head.
        reviews_approved = [
            *reviews,
            make_review("JeffChurch22", "APPROVED", self.sha, self.pushed + timedelta(minutes=20), 4),
        ]
        res_ok = rg.evaluate_pr_state(
            50, self.sha, self.pushed, reviews_approved, now=self.pushed + timedelta(minutes=30), qa_passed=True, writeup_posted=True
        )
        self.assertEqual(res_ok["state"], "READY_TO_MERGE")
        self.assertEqual(res_ok["blocking_reviewers"], [])

    def test_load_qa_verdicts_rejects_wrong_repo_host_and_future_timestamp(self) -> None:
        now = datetime(2026, 12, 31, 8, 30, tzinfo=timezone.utc)
        with tempfile.TemporaryDirectory() as tmp:
            vdir = Path(tmp)
            # Wrong repo with same PR number and SHA
            (vdir / "wrong_repo.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "pr_url": "https://github.com/org/repo-a/pull/50",
                    "verdict": "PASS",
                    "reviewer": "co-qa[bot]",
                    "reviewed_at": "2026-12-31T08:00:00Z",
                }),
                encoding="utf-8",
            )
            # Spoofed host with matching owner/repo path
            (vdir / "evil_host.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "pr_url": "https://evil.example/JeffChurch22/cyber-office-v1/pull/50",
                    "verdict": "PASS",
                    "reviewer": "co-qa[bot]",
                    "reviewed_at": "2026-12-31T08:00:00Z",
                }),
                encoding="utf-8",
            )
            # Missing repo identity altogether
            (vdir / "no_repo.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "pr_number": 50,
                    "verdict": "PASS",
                    "reviewer": "co-qa[bot]",
                    "reviewed_at": "2026-12-31T08:00:00Z",
                }),
                encoding="utf-8",
            )
            # Real FAIL for target repo
            (vdir / "real_fail.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "pr_url": "https://github.com/JeffChurch22/cyber-office-v1/pull/50",
                    "verdict": "FAIL",
                    "reviewer": "co-qa-verifier[bot]",
                    "reviewed_at": "2026-12-31T08:10:00Z",
                }),
                encoding="utf-8",
            )
            # Future-dated PASS (2099) must NOT override the real FAIL
            (vdir / "future_pass.json").write_text(
                json.dumps({
                    "head_sha": self.sha,
                    "pr_url": "https://github.com/JeffChurch22/cyber-office-v1/pull/50",
                    "verdict": "PASS",
                    "reviewer": "co-qa-verifier[bot]",
                    "reviewed_at": "2099-01-01T00:00:00Z",
                }),
                encoding="utf-8",
            )
            verdicts = rg.load_qa_verdicts_detailed(vdir, repo="JeffChurch22/cyber-office-v1", now=now)
            key = ("jeffchurch22/cyber-office-v1", 50, self.sha)
            self.assertIn(key, verdicts)
            self.assertEqual(verdicts[key]["verdict"], "FAIL")
            self.assertEqual(verdicts[key]["reviewer"], "co-qa-verifier[bot]")
            self.assertNotIn(("org/repo-a", 50, self.sha), verdicts)

    def test_run_check_persists_first_seen_before_broker_fetches_and_isolates_pr_errors(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            state_file = Path(tmp) / "alerts.json"
            args = argparse.Namespace(
                repo="JeffChurch22/cyber-office-v1",
                broker="fake",
                seat="co-boss",
                verdicts_dir=str(Path(tmp) / "verdicts"),
                state_file=str(state_file),
                max_loops=10,
                stale_minutes=120,
                notify_pr=False,
                json=True,
            )
            pulls = [
                {"number": 1, "head": {"sha": "sha1"}, "base": {"ref": "main"}, "draft": False, "user": {"login": "co-backend-lead[bot]"}, "title": "PR1", "html_url": ""},
                {"number": 2, "head": {"sha": "sha2"}, "base": {"ref": "main"}, "draft": False, "user": {"login": "co-frontend-lead[bot]"}, "title": "PR2", "html_url": ""},
            ]

            def fake_paginated(_broker, _seat, endpoint):
                if endpoint.endswith("/pulls?state=open"):
                    return pulls
                if "/pulls/1/reviews" in endpoint:
                    # Verify first_seen for PR #1 was already persisted BEFORE this fetch.
                    _, seen_mid = rg.load_gate_state(state_file)
                    self.assertIn(f"{args.repo}#1:sha1", seen_mid)
                    raise RuntimeError("transient network failure on PR #1")
                return []

            with (
                mock.patch.object(rg, "broker_api_get_paginated", side_effect=fake_paginated),
                mock.patch.object(rg, "fetch_unresolved_threads", return_value=0),
            ):
                rc = rg.run_check(args)
            self.assertEqual(rc, 0)
            _, first_seen = rg.load_gate_state(state_file)
            self.assertIn(f"{args.repo}#1:sha1", first_seen)
            self.assertIn(f"{args.repo}#2:sha2", first_seen)

    def test_writeup_requires_full_sha_markdown_headings_and_excludes_boss(self) -> None:
        short_only = [make_comment(valid_writeup_body(self.sha[:7]))]
        self.assertFalse(rg.has_results_writeup(short_only, head_sha=self.sha, allowed_authors=rg.ALLOWED_WRITEUP_AUTHORS))

        inline_placeholder = [
            make_comment(f"## Results Write-Up\nNot for {self.sha} yet. changes, review found, test results pending.")
        ]
        self.assertFalse(rg.has_results_writeup(inline_placeholder, head_sha=self.sha, allowed_authors=rg.ALLOWED_WRITEUP_AUTHORS))

        boss_comment = [make_comment(valid_writeup_body(self.sha), login="co-boss[bot]")]
        self.assertFalse(rg.has_results_writeup(boss_comment, head_sha=self.sha, allowed_authors=rg.ALLOWED_WRITEUP_AUTHORS))

        lead_comment = [make_comment(valid_writeup_body(self.sha), login="co-backend-lead[bot]")]
        self.assertTrue(rg.has_results_writeup(lead_comment, head_sha=self.sha, allowed_authors=rg.ALLOWED_WRITEUP_AUTHORS))

    def test_fetch_unresolved_threads_raises_runtime_error_on_null_pull_request(self) -> None:
        with mock.patch.object(rg, "broker_api_post", return_value={"data": {"repository": {"pullRequest": None}}}):
            with self.assertRaises(RuntimeError):
                rg.fetch_unresolved_threads(Path("b"), "co-boss", "JeffChurch22/cyber-office-v1", 50)

    def test_explicit_qa_fail_under_loop_cap_returns_ready_to_fix(self) -> None:
        reviews = [
            make_review("griffin-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=10), 1),
            make_review("shaggy-cyber-office[bot]", "APPROVED", self.sha, self.pushed + timedelta(minutes=15), 2),
        ]
        res = rg.evaluate_pr_state(
            50, self.sha, self.pushed, reviews, now=self.pushed + timedelta(minutes=30), qa_passed=False, qa_failed=True, writeup_posted=True, loop_count=3
        )
        self.assertEqual(res["state"], "READY_TO_FIX")

    def test_save_gate_state_is_atomic(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            state_file = Path(tmp) / "alerts.json"
            rg.save_gate_state(state_file, {"k1"}, {"k1": "2026-12-31T00:00:00Z"})
            self.assertTrue(state_file.is_file())
            self.assertEqual([p.name for p in Path(tmp).iterdir()], ["alerts.json"])

    def test_count_fix_loops_excludes_human_resets_after_jeff_and_counts_qa_fails(self) -> None:
        base = datetime(2026, 12, 29, 10, 0, tzinfo=timezone.utc)
        reviews = [
            make_review("JeffChurch22", "CHANGES_REQUESTED", f"h{i}", base + timedelta(minutes=i), i)
            for i in range(1, 11)
        ]
        # Before reset: Jeff's reviews do not count as automated loops.
        self.assertEqual(rg.count_fix_loops(reviews, comments=[]), 0)

        # Automated review before Jeff's comment is cleared by Jeff's intervention.
        reviews_with_reset = [
            make_review("griffin-cyber-office[bot]", "CHANGES_REQUESTED", "old1", base + timedelta(minutes=5), 101),
            make_review("griffin-cyber-office[bot]", "CHANGES_REQUESTED", "new1", base + timedelta(minutes=30), 102),
        ]
        comments = [make_comment("Resetting after escalation", login="JeffChurch22", ts=base + timedelta(minutes=20))]
        self.assertEqual(rg.count_fix_loops(reviews_with_reset, comments=comments, qa_fail_shas={"new2"}), 2)

    def test_unwrap_broker_response_raises_on_non_2xx_status(self) -> None:
        with self.assertRaises(RuntimeError):
            rg.unwrap_broker_response({"status": 403, "body": {"message": "Forbidden"}})
        with self.assertRaises(RuntimeError):
            rg.unwrap_broker_response({"status": True, "body": {}})

    def test_alert_key_includes_repo_and_is_persisted_per_post(self) -> None:
        r1 = rg.evaluate_pr_state(1, self.sha, self.pushed, [], now=self.pushed + timedelta(hours=3), repo="org/repo-a")
        r2 = rg.evaluate_pr_state(1, self.sha, self.pushed, [], now=self.pushed + timedelta(hours=3), repo="org/repo-b")
        self.assertNotEqual(r1["alert_key"], r2["alert_key"])

        with tempfile.TemporaryDirectory() as tmp:
            state_file = Path(tmp) / "alerts.json"
            args = argparse.Namespace(
                repo="JeffChurch22/cyber-office-v1",
                broker="fake",
                seat="co-boss",
                verdicts_dir=str(Path(tmp) / "verdicts"),
                state_file=str(state_file),
                max_loops=10,
                stale_minutes=120,
                notify_pr=True,
                json=True,
            )
            now = datetime.now(timezone.utc)
            old_ts = (now - timedelta(hours=3)).isoformat().replace("+00:00", "Z")
            rg.save_gate_state(
                state_file,
                set(),
                {
                    f"{args.repo}#1:sha1": old_ts,
                    f"{args.repo}#2:sha2": old_ts,
                },
            )
            pulls = [
                {"number": 1, "head": {"sha": "sha1"}, "base": {"ref": "main"}, "draft": False, "user": {"login": "co-backend-lead[bot]"}, "title": "PR1", "html_url": ""},
                {"number": 2, "head": {"sha": "sha2"}, "base": {"ref": "main"}, "draft": False, "user": {"login": "co-frontend-lead[bot]"}, "title": "PR2", "html_url": ""},
            ]

            calls = {"count": 0}

            def fake_post(*_a, **_kw) -> None:
                calls["count"] += 1
                if calls["count"] == 2:
                    raise RuntimeError("boom on PR #2")

            with (
                mock.patch.object(rg, "broker_api_get_paginated", side_effect=[pulls, [], [], [], []]),
                mock.patch.object(rg, "fetch_unresolved_threads", return_value=0),
                mock.patch.object(rg, "broker_post_comment", side_effect=fake_post),
            ):
                with self.assertRaises(RuntimeError):
                    rg.run_check(args)

            alerted, _ = rg.load_gate_state(state_file)
            self.assertIn(f"{args.repo}#1:sha1", alerted)
            self.assertNotIn(f"{args.repo}#2:sha2", alerted)

    def test_is_eligible_pr_filters_draft_base_and_author(self) -> None:
        base_pr = {
            "number": 50,
            "draft": False,
            "base": {"ref": "main"},
            "user": {"login": "co-backend-lead[bot]"},
        }
        self.assertTrue(rg.is_eligible_pr(base_pr))
        self.assertFalse(rg.is_eligible_pr({**base_pr, "draft": True}))
        self.assertFalse(rg.is_eligible_pr({**base_pr, "base": {"ref": "dev"}}))
        self.assertFalse(rg.is_eligible_pr({**base_pr, "user": {"login": "JeffChurch22"}}))

    def test_broker_api_get_paginated_fetches_multiple_pages(self) -> None:
        page1 = [{"id": i} for i in range(100)]
        page2 = [{"id": 100}, {"id": 101}]
        with mock.patch.object(rg, "broker_api_get", side_effect=[page1, page2]) as m:
            items = rg.broker_api_get_paginated(Path("b"), "co-boss", "/repos/o/r/pulls?state=open", per_page=100)
        self.assertEqual(len(items), 102)
        self.assertEqual(m.call_count, 2)


if __name__ == "__main__":
    unittest.main()
