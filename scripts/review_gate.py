#!/usr/bin/env python3
"""Dual-review gate checker for Cyber Office PRs.

Checks open PRs on JeffChurch22/cyber-office-v1 against the exact head_sha:
  - WAITING_FOR_BOTH: at least one required reviewer has not submitted yet (< 2h).
  - STALE_ALERT:      at least one required reviewer is silent >= 2 hours (one-shot alert).
  - READY_TO_FIX:     both submitted and at least one requested changes (batched fix round).
  - ESCALATE_MAX_LOOPS: batched changes requested at or above loop limit (10).
  - WAITING_FOR_APPROVAL: both submitted, none requested changes, not all APPROVED.
  - WAITING_FOR_QA_OR_WRITEUP: both APPROVED, waiting on co-qa PASS or Results Write-Up.
  - READY_TO_MERGE:   both APPROVED + co-qa PASS + Results Write-Up posted (Boss may merge).
"""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
import tempfile
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

REQUIRED_REVIEWERS = (
    "griffin-cyber-office[bot]",
    "shaggy-cyber-office[bot]",
)
MAX_NON_HUMAN_LOOPS = 10
STALE_AFTER_SECONDS = 2 * 60 * 60
DEFAULT_REPO = "JeffChurch22/cyber-office-v1"
DEFAULT_BROKER = Path(r"C:\Users\jeffl\CyberOfficeGitHub\co_github.py")
DEFAULT_STATE_FILE = Path(".office/audits/review_gate_alerts.json")


def parse_iso(ts: str) -> datetime:
    """Parse an ISO-8601 UTC timestamp into a timezone-aware datetime."""
    cleaned = ts.strip()
    if cleaned.endswith("Z"):
        cleaned = cleaned[:-1] + "+00:00"
    dt = datetime.fromisoformat(cleaned)
    if dt.tzinfo is None:
        return dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc)


def latest_reviews_for_sha(
    reviews: list[dict[str, Any]],
    head_sha: str,
    required_reviewers: tuple[str, ...] = REQUIRED_REVIEWERS,
) -> dict[str, dict[str, Any]]:
    """Return the latest review submitted by each required reviewer for head_sha."""
    latest: dict[str, dict[str, Any]] = {}
    required_set = set(required_reviewers)
    for rev in reviews:
        if rev.get("commit_id") != head_sha:
            continue
        user = rev.get("user") or {}
        login = user.get("login") or ""
        if login not in required_set:
            continue
        submitted = rev.get("submitted_at") or ""
        prev = latest.get(login)
        if prev is None or parse_iso(submitted) >= parse_iso(prev.get("submitted_at") or "1970-01-01T00:00:00Z"):
            latest[login] = {
                "login": login,
                "state": (rev.get("state") or "").upper(),
                "submitted_at": submitted,
                "review_id": rev.get("id"),
                "url": rev.get("html_url") or "",
            }
    return latest


def evaluate_pr_state(
    pr_number: int,
    head_sha: str,
    pushed_at: datetime,
    reviews: list[dict[str, Any]],
    *,
    now: datetime,
    qa_passed: bool = False,
    writeup_posted: bool = False,
    loop_count: int = 0,
    max_loops: int = MAX_NON_HUMAN_LOOPS,
    stale_after_seconds: int = STALE_AFTER_SECONDS,
    required_reviewers: tuple[str, ...] = REQUIRED_REVIEWERS,
) -> dict[str, Any]:
    """Compute the dual-review gate state for a single PR snapshot."""
    latest = latest_reviews_for_sha(reviews, head_sha, required_reviewers)
    missing = [r for r in required_reviewers if r not in latest]
    age_seconds = max(0, int((now - pushed_at).total_seconds()))
    alert_key = f"{pr_number}:{head_sha}"

    result: dict[str, Any] = {
        "pr_number": pr_number,
        "head_sha": head_sha,
        "age_seconds": age_seconds,
        "missing_reviewers": missing,
        "submitted_reviewers": latest,
        "loop_count": loop_count,
        "max_loops": max_loops,
        "qa_passed": qa_passed,
        "writeup_posted": writeup_posted,
        "alert_key": alert_key,
    }

    if missing:
        result["state"] = "STALE_ALERT" if age_seconds >= stale_after_seconds else "WAITING_FOR_BOTH"
        return result

    states = {r: latest[r]["state"] for r in required_reviewers}
    if any(st == "CHANGES_REQUESTED" for st in states.values()):
        result["state"] = "ESCALATE_MAX_LOOPS" if loop_count >= max_loops else "READY_TO_FIX"
        return result

    if all(st == "APPROVED" for st in states.values()):
        result["state"] = "READY_TO_MERGE" if (qa_passed and writeup_posted) else "WAITING_FOR_QA_OR_WRITEUP"
        return result

    result["state"] = "WAITING_FOR_APPROVAL"
    return result


def load_alert_state(state_file: Path) -> set[str]:
    if not state_file.is_file():
        return set()
    try:
        data = json.loads(state_file.read_text(encoding="utf-8"))
        return set(data.get("alerted_keys") or [])
    except (json.JSONDecodeError, OSError):
        return set()


def save_alert_state(state_file: Path, alerted_keys: set[str]) -> None:
    state_file.parent.mkdir(parents=True, exist_ok=True)
    payload = {"alerted_keys": sorted(alerted_keys)}
    state_file.write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8")


def filter_new_alerts(results: list[dict[str, Any]], alerted_keys: set[str]) -> list[dict[str, Any]]:
    """Return only STALE_ALERT entries whose alert_key has not been alerted yet."""
    return [r for r in results if r.get("state") == "STALE_ALERT" and r.get("alert_key") not in alerted_keys]


def has_results_writeup(comments: list[dict[str, Any]]) -> bool:
    return any("Results Write-Up" in (c.get("body") or "") for c in comments)


def count_fix_loops(reviews: list[dict[str, Any]]) -> int:
    """Count distinct commit_ids that received at least one CHANGES_REQUESTED review."""
    shas = {
        rev.get("commit_id")
        for rev in reviews
        if (rev.get("state") or "").upper() == "CHANGES_REQUESTED" and rev.get("commit_id")
    }
    return len(shas)


def load_qa_verdicts(verdicts_dir: Path) -> dict[str, bool]:
    """Map head_sha -> True when a local QA verdict file records PASS."""
    by_sha: dict[str, bool] = {}
    if not verdicts_dir.is_dir():
        return by_sha
    for path in verdicts_dir.glob("*.json"):
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except (json.JSONDecodeError, OSError):
            continue
        sha = data.get("head_sha")
        if sha:
            by_sha[sha] = (data.get("verdict") or "").upper() == "PASS"
    return by_sha


def unwrap_broker_response(payload: Any) -> Any:
    """Unwrap co_github.py api envelope {'body': ..., 'status': ...} when present."""
    if isinstance(payload, dict) and "status" in payload and "body" in payload:
        return payload["body"]
    return payload


def broker_api_get(broker: Path, seat: str, endpoint: str) -> Any:
    proc = subprocess.run(
        [sys.executable, str(broker), "api", seat, "GET", endpoint],
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"Broker GET {endpoint} failed ({proc.returncode}): {proc.stderr.strip()}")
    return unwrap_broker_response(json.loads(proc.stdout))


def broker_post_comment(broker: Path, seat: str, repo: str, pr_number: int, body: str) -> None:
    owner, name = repo.split("/", 1)
    with tempfile.NamedTemporaryFile("w", suffix=".md", delete=False, encoding="utf-8") as tmp:
        tmp.write(body)
        tmp_path = Path(tmp.name)
    try:
        proc = subprocess.run(
            [sys.executable, str(broker), "comment", seat, owner, name, str(pr_number), "--body-file", str(tmp_path)],
            capture_output=True,
            text=True,
            check=False,
        )
        if proc.returncode != 0:
            raise RuntimeError(f"Broker comment on PR #{pr_number} failed ({proc.returncode}): {proc.stderr.strip()}")
    finally:
        tmp_path.unlink(missing_ok=True)


def run_check(args: argparse.Namespace) -> int:
    now = datetime.now(timezone.utc)
    verdicts = load_qa_verdicts(Path(args.verdicts_dir))
    pulls = broker_api_get(Path(args.broker), args.seat, f"/repos/{args.repo}/pulls?state=open&per_page=50")
    results: list[dict[str, Any]] = []

    for pr in pulls:
        pr_number = int(pr["number"])
        head_sha = pr["head"]["sha"]
        commit = broker_api_get(Path(args.broker), args.seat, f"/repos/{args.repo}/commits/{head_sha}")
        commit_ts = (commit.get("commit", {}).get("committer", {}).get("date")) or pr.get("updated_at")
        pushed_at = parse_iso(commit_ts)
        reviews = broker_api_get(Path(args.broker), args.seat, f"/repos/{args.repo}/pulls/{pr_number}/reviews?per_page=100")
        comments = broker_api_get(Path(args.broker), args.seat, f"/repos/{args.repo}/issues/{pr_number}/comments?per_page=100")

        entry = evaluate_pr_state(
            pr_number=pr_number,
            head_sha=head_sha,
            pushed_at=pushed_at,
            reviews=reviews,
            now=now,
            qa_passed=verdicts.get(head_sha, False),
            writeup_posted=has_results_writeup(comments),
            loop_count=count_fix_loops(reviews),
            max_loops=args.max_loops,
            stale_after_seconds=args.stale_minutes * 60,
        )
        entry["title"] = pr.get("title") or ""
        entry["url"] = pr.get("html_url") or ""
        results.append(entry)

    state_file = Path(args.state_file)
    alerted_keys = load_alert_state(state_file)
    new_alerts = filter_new_alerts(results, alerted_keys)

    if args.notify_pr and new_alerts:
        for alert in new_alerts:
            missing_list = ", ".join(f"`{r}`" for r in alert["missing_reviewers"])
            hours = round(alert["age_seconds"] / 3600, 1)
            msg = (
                f"@JeffChurch22 **Stale dual-review alert** on PR #{alert['pr_number']} "
                f"(`{alert['head_sha'][:7]}`): {missing_list} has not submitted a review after "
                f"**{hours}h**. Pausing fixes until both Griffin and Shaggy submit on this commit."
            )
            broker_post_comment(Path(args.broker), args.seat, args.repo, alert["pr_number"], msg)
            alerted_keys.add(alert["alert_key"])
        save_alert_state(state_file, alerted_keys)

    if args.json:
        print(json.dumps({"checked_at": now.isoformat(), "results": results, "new_alerts": [a["alert_key"] for a in new_alerts]}, indent=2))
    else:
        for r in results:
            missing = ",".join(r["missing_reviewers"]) or "none"
            print(f"PR #{r['pr_number']} [{r['head_sha'][:7]}] {r['state']} (age={r['age_seconds']//60}m, loops={r['loop_count']}/{r['max_loops']}, missing={missing})")
    return 0


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="Cyber Office dual-review gate checker.")
    sub = p.add_subparsers(dest="command", required=True)
    c = sub.add_parser("check", help="Check all open PRs for dual-review gate status.")
    c.add_argument("--repo", default=DEFAULT_REPO)
    c.add_argument("--broker", default=str(DEFAULT_BROKER))
    c.add_argument("--seat", default="co-boss")
    c.add_argument("--verdicts-dir", default=".office/verdicts")
    c.add_argument("--state-file", default=str(DEFAULT_STATE_FILE))
    c.add_argument("--max-loops", type=int, default=MAX_NON_HUMAN_LOOPS)
    c.add_argument("--stale-minutes", type=int, default=STALE_AFTER_SECONDS // 60)
    c.add_argument("--notify-pr", action="store_true", help="Post a one-shot @JeffChurch22 comment for new STALE_ALERT PRs.")
    c.add_argument("--json", action="store_true")
    return p


def main() -> int:
    args = build_parser().parse_args()
    if args.command == "check":
        return run_check(args)
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
