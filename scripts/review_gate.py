#!/usr/bin/env python3
"""Dual-review gate checker for Cyber Office PRs.

Checks eligible open PRs (non-draft, targeting main, authored by a lead bot)
on JeffChurch22/cyber-office-v1 against the exact head_sha:
  - WAITING_FOR_BOTH: at least one required reviewer lacks a decisive review (< 2h).
  - STALE_ALERT:      at least one required reviewer is silent >= 2 hours (one-shot alert).
  - READY_TO_FIX:     blocking CHANGES_REQUESTED or unresolved threads need a fix round.
  - ESCALATE_MAX_LOOPS: automated non-human review/QA rounds hit loop limit (10).
  - WAITING_FOR_APPROVAL: both submitted, none requested changes, not all APPROVED.
  - WAITING_FOR_QA_OR_WRITEUP: both APPROVED, clean threads, waiting on co-qa PASS or Results Write-Up.
  - READY_TO_MERGE:   both APPROVED + zero blocking reviews + zero unresolved threads
                      + co-qa PASS + valid head_sha-bound Results Write-Up (Boss may merge).
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
import tempfile
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any

REQUIRED_REVIEWERS = (
    "griffin-cyber-office[bot]",
    "shaggy-cyber-office[bot]",
)
ALLOWED_PR_AUTHORS = (
    "co-backend-lead[bot]",
    "co-frontend-lead[bot]",
)
ALLOWED_WRITEUP_AUTHORS = (
    "co-backend-lead[bot]",
    "co-frontend-lead[bot]",
    "JeffChurch22",
)
HUMAN_USERS = ("JeffChurch22",)
QA_REVIEWER_LOGINS = frozenset({
    "qa",
    "co-qa",
    "co-qa[bot]",
    "co-qa-verifier",
    "co-qa-verifier[bot]",
})
DECISIVE_STATES = frozenset({"APPROVED", "CHANGES_REQUESTED"})
DEFAULT_BASE_BRANCH = "main"
MAX_NON_HUMAN_LOOPS = 10
MAX_PAGINATION_PAGES = 100
STALE_AFTER_SECONDS = 2 * 60 * 60
MAX_FUTURE_SKEW_SECONDS = 5 * 60
DEFAULT_REPO = "JeffChurch22/cyber-office-v1"
DEFAULT_BROKER = Path(r"C:\Users\jeffl\CyberOfficeGitHub\co_github.py")
DEFAULT_STATE_FILE = Path(".office/audits/review_gate_alerts.json")

_PR_URL_RE = re.compile(
    r"^https?://(?:www\.)?github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/(\d+)(?:$|[/?#])",
    re.IGNORECASE,
)
_REPO_RE = re.compile(r"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$")
_WRITEUP_HEADING_RE = re.compile(r"(?im)^#{1,4}\s*(?:[^\n]*\b)?Results Write-Up\b")
_CHANGES_SECTION_RE = re.compile(r"(?im)^#{1,6}\s+(?:what\s+changed|changes|summary)\b")
_REVIEW_SECTION_RE = re.compile(r"(?im)^#{1,6}\s+(?:code\s+review(?:\s+outcomes?)?|review\s+outcomes?|reviews?|deferred\s*/\s*notes)\b")
_TESTS_SECTION_RE = re.compile(r"(?im)^#{1,6}\s+(?:final\s+test\s+results?|test\s+results?|verification)\b")

_GRAPHQL_THREADS_QUERY = """
query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewThreads(first: 100, after: $after) {
        pageInfo {
          hasNextPage
          endCursor
        }
        nodes {
          isResolved
        }
      }
    }
  }
}
"""


def parse_iso(ts: str) -> datetime:
    """Parse an ISO-8601 UTC timestamp into a timezone-aware datetime."""
    cleaned = ts.strip()
    if cleaned.endswith("Z"):
        cleaned = cleaned[:-1] + "+00:00"
    dt = datetime.fromisoformat(cleaned)
    if dt.tzinfo is None:
        return dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc)


def parse_iso_optional(ts: Any) -> datetime | None:
    """Parse an ISO-8601 timestamp, returning None when missing or invalid."""
    if not isinstance(ts, str) or not ts.strip():
        return None
    try:
        return parse_iso(ts)
    except ValueError:
        return None


def latest_decisive_reviews_by_user(
    reviews: list[dict[str, Any]],
    head_sha: str | None = None,
) -> dict[str, dict[str, Any]]:
    """Return each reviewer's latest decisive (APPROVED/CHANGES_REQUESTED) review.

    When head_sha is provided, only reviews targeting that exact commit are considered.
    When head_sha is None, the full PR review history is considered.
    """
    latest: dict[str, dict[str, Any]] = {}
    for rev in reviews:
        if head_sha is not None and rev.get("commit_id") != head_sha:
            continue
        state = (rev.get("state") or "").upper()
        if state not in DECISIVE_STATES:
            continue
        submitted_raw = rev.get("submitted_at") or ""
        submitted_dt = parse_iso_optional(submitted_raw)
        if submitted_dt is None:
            continue
        user = rev.get("user") or {}
        login = user.get("login") or ""
        if not login:
            continue
        prev = latest.get(login)
        prev_dt = parse_iso_optional(prev["submitted_at"]) if prev else None
        if prev is None or prev_dt is None or (submitted_dt, rev.get("id") or 0) >= (prev_dt, prev.get("review_id") or 0):
            latest[login] = {
                "login": login,
                "state": state,
                "submitted_at": submitted_raw,
                "review_id": rev.get("id"),
                "url": rev.get("html_url") or "",
                "commit_id": rev.get("commit_id") or "",
            }
    return latest


def latest_reviews_for_sha(
    reviews: list[dict[str, Any]],
    head_sha: str,
    required_reviewers: tuple[str, ...] = REQUIRED_REVIEWERS,
) -> dict[str, dict[str, Any]]:
    """Return the latest decisive review submitted by each required reviewer for head_sha."""
    by_user = latest_decisive_reviews_by_user(reviews, head_sha)
    required_set = set(required_reviewers)
    return {login: entry for login, entry in by_user.items() if login in required_set}


def blocking_change_requests_for_sha(
    reviews: list[dict[str, Any]],
    head_sha: str,
    required_reviewers: tuple[str, ...] = REQUIRED_REVIEWERS,
) -> list[dict[str, Any]]:
    """Return non-required reviewers whose latest decisive review across the PR is CHANGES_REQUESTED."""
    del head_sha  # Non-required vetoes persist across pushes until approved or dismissed.
    by_user = latest_decisive_reviews_by_user(reviews, head_sha=None)
    required_set = set(required_reviewers)
    return [
        entry
        for login, entry in sorted(by_user.items())
        if login not in required_set and entry["state"] == "CHANGES_REQUESTED"
    ]


def evaluate_pr_state(
    pr_number: int,
    head_sha: str,
    pushed_at: datetime,
    reviews: list[dict[str, Any]],
    *,
    now: datetime,
    repo: str = DEFAULT_REPO,
    qa_passed: bool = False,
    qa_failed: bool = False,
    writeup_posted: bool = False,
    unresolved_threads: int = 0,
    loop_count: int = 0,
    max_loops: int = MAX_NON_HUMAN_LOOPS,
    stale_after_seconds: int = STALE_AFTER_SECONDS,
    required_reviewers: tuple[str, ...] = REQUIRED_REVIEWERS,
) -> dict[str, Any]:
    """Compute the dual-review gate state for a single PR snapshot."""
    latest = latest_reviews_for_sha(reviews, head_sha, required_reviewers)
    non_required_blocks = blocking_change_requests_for_sha(reviews, head_sha, required_reviewers)
    missing = [r for r in required_reviewers if r not in latest]
    age_seconds = max(0, int((now - pushed_at).total_seconds()))
    alert_key = f"{repo}#{pr_number}:{head_sha}"

    result: dict[str, Any] = {
        "repo": repo,
        "pr_number": pr_number,
        "head_sha": head_sha,
        "age_seconds": age_seconds,
        "missing_reviewers": missing,
        "submitted_reviewers": latest,
        "blocking_reviewers": [entry["login"] for entry in non_required_blocks],
        "unresolved_threads": unresolved_threads,
        "loop_count": loop_count,
        "max_loops": max_loops,
        "qa_passed": qa_passed,
        "qa_failed": qa_failed,
        "writeup_posted": writeup_posted,
        "alert_key": alert_key,
    }

    if missing:
        result["state"] = "STALE_ALERT" if age_seconds >= stale_after_seconds else "WAITING_FOR_BOTH"
        return result

    states = {r: latest[r]["state"] for r in required_reviewers}
    if any(st == "CHANGES_REQUESTED" for st in states.values()) or non_required_blocks:
        result["state"] = "ESCALATE_MAX_LOOPS" if loop_count >= max_loops else "READY_TO_FIX"
        return result

    if all(st == "APPROVED" for st in states.values()):
        if unresolved_threads > 0 or qa_failed:
            result["state"] = "ESCALATE_MAX_LOOPS" if loop_count >= max_loops else "READY_TO_FIX"
            return result
        if not qa_passed and loop_count >= max_loops:
            result["state"] = "ESCALATE_MAX_LOOPS"
            return result
        result["state"] = "READY_TO_MERGE" if (qa_passed and writeup_posted) else "WAITING_FOR_QA_OR_WRITEUP"
        return result

    result["state"] = "WAITING_FOR_APPROVAL"
    return result


def load_gate_state(state_file: Path) -> tuple[set[str], dict[str, str]]:
    """Load persisted alerted keys and first-seen head timestamps."""
    if not state_file.is_file():
        return set(), {}
    try:
        data = json.loads(state_file.read_text(encoding="utf-8"))
        if not isinstance(data, dict):
            return set(), {}
        alerted = {str(k) for k in (data.get("alerted_keys") or [])}
        raw_seen = data.get("first_seen") or {}
        first_seen = {str(k): str(v) for k, v in raw_seen.items()} if isinstance(raw_seen, dict) else {}
        return alerted, first_seen
    except (json.JSONDecodeError, OSError, UnicodeDecodeError) as exc:
        print(f"WARN: failed to load gate state {state_file}: {exc}", file=sys.stderr)
        return set(), {}


def save_gate_state(state_file: Path, alerted_keys: set[str], first_seen: dict[str, str]) -> None:
    """Persist alerted keys and first-seen head timestamps atomically."""
    state_file.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "alerted_keys": sorted(alerted_keys),
        "first_seen": dict(sorted(first_seen.items())),
    }
    text = json.dumps(payload, indent=2) + "\n"
    tmp_path: Path | None = None
    try:
        with tempfile.NamedTemporaryFile(
            "w",
            dir=str(state_file.parent),
            prefix=f".{state_file.name}.",
            suffix=".tmp",
            delete=False,
            encoding="utf-8",
        ) as tmp:
            tmp.write(text)
            tmp.flush()
            os.fsync(tmp.fileno())
            tmp_path = Path(tmp.name)
        os.replace(tmp_path, state_file)
    except Exception:
        if tmp_path is not None:
            tmp_path.unlink(missing_ok=True)
        raise


def load_alert_state(state_file: Path) -> set[str]:
    alerted, _ = load_gate_state(state_file)
    return alerted


def save_alert_state(state_file: Path, alerted_keys: set[str]) -> None:
    _, first_seen = load_gate_state(state_file)
    save_gate_state(state_file, alerted_keys, first_seen)


def filter_new_alerts(results: list[dict[str, Any]], alerted_keys: set[str]) -> list[dict[str, Any]]:
    """Return only STALE_ALERT entries whose alert_key has not been alerted yet."""
    return [r for r in results if r.get("state") == "STALE_ALERT" and r.get("alert_key") not in alerted_keys]


def _mentions_sha(body: str, head_sha: str, *, require_full: bool = True) -> bool:
    sha = head_sha.strip()
    if not sha:
        return False
    tokens = {sha}
    if not require_full and len(sha) >= 7:
        tokens.add(sha[:7])
    for tok in tokens:
        if re.search(rf"(?<![0-9a-fA-F]){re.escape(tok)}(?![0-9a-fA-F])", body, flags=re.IGNORECASE):
            return True
    return False


_ANY_HEADING_RE = re.compile(r"(?m)^#{1,6}\s+")


def _has_nonempty_section(body: str, heading_re: re.Pattern[str]) -> bool:
    """Return True when heading_re matches a section containing non-whitespace body text."""
    for match in heading_re.finditer(body):
        line_end = body.find("\n", match.end())
        if line_end == -1:
            continue
        rest = body[line_end + 1 :]
        next_heading = _ANY_HEADING_RE.search(rest)
        section_body = rest[: next_heading.start()] if next_heading else rest
        if section_body.strip():
            return True
    return False


def has_results_writeup(
    comments: list[dict[str, Any]],
    *,
    head_sha: str,
    allowed_authors: tuple[str, ...] | None = None,
) -> bool:
    """Return True when a comment is a valid Results Write-Up bound to the full head_sha."""
    allowed_set = {a.lower() for a in allowed_authors} if allowed_authors else None
    for c in comments:
        body = c.get("body") or ""
        if not body:
            continue
        if allowed_set is not None:
            login = ((c.get("user") or {}).get("login") or "").lower()
            if login not in allowed_set:
                continue
        if not _WRITEUP_HEADING_RE.search(body):
            continue
        if not _mentions_sha(body, head_sha, require_full=True):
            continue
        if (
            _has_nonempty_section(body, _CHANGES_SECTION_RE)
            and _has_nonempty_section(body, _REVIEW_SECTION_RE)
            and _has_nonempty_section(body, _TESTS_SECTION_RE)
        ):
            return True
    return False


def latest_human_interaction_time(
    reviews: list[dict[str, Any]],
    comments: list[dict[str, Any]],
    human_users: tuple[str, ...] = HUMAN_USERS,
) -> datetime | None:
    """Find the most recent review or comment timestamp from a human user."""
    human_set = {u.lower() for u in human_users}
    latest: datetime | None = None
    for rev in reviews:
        login = ((rev.get("user") or {}).get("login") or "").lower()
        if login not in human_set:
            continue
        dt = parse_iso_optional(rev.get("submitted_at"))
        if dt and (latest is None or dt > latest):
            latest = dt
    for c in comments:
        login = ((c.get("user") or {}).get("login") or "").lower()
        if login not in human_set:
            continue
        dt = parse_iso_optional(c.get("created_at"))
        if dt and (latest is None or dt > latest):
            latest = dt
    return latest


def count_fix_loops(
    reviews: list[dict[str, Any]],
    comments: list[dict[str, Any]] | None = None,
    *,
    human_users: tuple[str, ...] = HUMAN_USERS,
    qa_fail_shas: set[str] | None = None,
) -> int:
    """Count distinct automated non-human review/QA rounds since the last human interaction."""
    human_set = {u.lower() for u in human_users}
    reset_at = latest_human_interaction_time(reviews, comments or [], human_users)
    shas: set[str] = set()
    for rev in reviews:
        if (rev.get("state") or "").upper() != "CHANGES_REQUESTED":
            continue
        commit_id = rev.get("commit_id")
        if not commit_id:
            continue
        login = ((rev.get("user") or {}).get("login") or "").lower()
        if not login or login in human_set:
            continue
        dt = parse_iso_optional(rev.get("submitted_at"))
        if dt is None:
            continue
        if reset_at is not None and dt <= reset_at:
            continue
        shas.add(commit_id)
    if qa_fail_shas:
        shas.update(s for s in qa_fail_shas if s)
    return len(shas)


def _extract_repo_and_pr_number(data: dict[str, Any]) -> tuple[str, int] | None:
    url_repo: str | None = None
    url_pr: int | None = None
    pr_url = data.get("pr_url")
    if pr_url is not None:
        if not isinstance(pr_url, str) or not pr_url.strip():
            return None
        match = _PR_URL_RE.match(pr_url.strip())
        if not match:
            return None
        url_repo = match.group(1).lower()
        url_pr = int(match.group(2))

    raw_repo = data.get("repo")
    field_repo: str | None = None
    if raw_repo is not None:
        if not isinstance(raw_repo, str) or not _REPO_RE.match(raw_repo.strip()):
            return None
        field_repo = raw_repo.strip().lower()

    if field_repo and url_repo and field_repo != url_repo:
        return None
    repo = field_repo or url_repo
    if not repo:
        return None

    raw_pr = data.get("pr_number")
    field_pr: int | None = None
    if raw_pr is not None:
        if isinstance(raw_pr, int) and not isinstance(raw_pr, bool):
            field_pr = raw_pr
        elif isinstance(raw_pr, str) and raw_pr.strip().isdigit():
            field_pr = int(raw_pr.strip())
        else:
            return None

    if field_pr is not None and url_pr is not None and field_pr != url_pr:
        return None
    pr_number = field_pr if field_pr is not None else url_pr
    if pr_number is None:
        return None
    return repo, pr_number


def load_qa_verdicts_detailed(
    verdicts_dir: Path,
    *,
    repo: str | None = None,
    now: datetime | None = None,
    max_future_skew_seconds: int = MAX_FUTURE_SKEW_SECONDS,
) -> dict[tuple[str, int, str], dict[str, Any]]:
    """Map (repo, pr_number, head_sha) -> newest valid QA verdict (FAIL wins timestamp ties)."""
    by_key: dict[tuple[str, int, str], dict[str, Any]] = {}
    if not verdicts_dir.is_dir():
        return by_key
    target_repo = repo.lower() if repo else None
    effective_now = now or datetime.now(timezone.utc)
    max_allowed_dt = effective_now + timedelta(seconds=max_future_skew_seconds)

    for path in sorted(verdicts_dir.glob("*.json")):
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except (json.JSONDecodeError, OSError, UnicodeDecodeError) as exc:
            raise RuntimeError(f"Unreadable or corrupt QA verdict file {path.name}: {exc}") from exc
        if not isinstance(data, dict):
            continue
        sha = data.get("head_sha")
        if not isinstance(sha, str) or not sha.strip():
            continue
        verdict = (data.get("verdict") or "").strip().upper() if isinstance(data.get("verdict"), str) else ""
        if verdict not in {"PASS", "FAIL"}:
            continue
        reviewer = (data.get("reviewer") or "").strip().lower() if isinstance(data.get("reviewer"), str) else ""
        if reviewer not in QA_REVIEWER_LOGINS:
            continue
        extracted = _extract_repo_and_pr_number(data)
        if extracted is None:
            continue
        verdict_repo, pr_number = extracted
        if target_repo is not None and verdict_repo != target_repo:
            continue
        reviewed_dt = parse_iso_optional(data.get("reviewed_at"))
        ts_fallback = False
        if verdict == "FAIL":
            if reviewed_dt is None or reviewed_dt > max_allowed_dt:
                reviewed_dt = effective_now
                ts_fallback = True
        else:
            if reviewed_dt is None or reviewed_dt > max_allowed_dt:
                continue

        key = (verdict_repo, pr_number, sha.strip())
        candidate = {
            "repo": verdict_repo,
            "pr_number": pr_number,
            "head_sha": sha.strip(),
            "verdict": verdict,
            "reviewer": reviewer,
            "reviewed_at": data.get("reviewed_at"),
            "_dt": reviewed_dt,
            "_ts_fallback": ts_fallback,
        }
        prev = by_key.get(key)
        if prev is None:
            by_key[key] = candidate
            continue
        if verdict == "FAIL" and ts_fallback:
            if prev["verdict"] != "FAIL" or reviewed_dt >= prev["_dt"]:
                by_key[key] = candidate
        elif prev["verdict"] == "FAIL" and prev.get("_ts_fallback"):
            if verdict == "FAIL" and reviewed_dt > prev["_dt"]:
                by_key[key] = candidate
        elif reviewed_dt > prev["_dt"] or (reviewed_dt == prev["_dt"] and verdict == "FAIL"):
            by_key[key] = candidate
    return by_key


def load_qa_verdicts(
    verdicts_dir: Path,
    *,
    repo: str | None = None,
    now: datetime | None = None,
) -> dict[tuple[str, int, str], bool]:
    """Map (repo, pr_number, head_sha) -> True when the winning QA verdict is PASS."""
    detailed = load_qa_verdicts_detailed(verdicts_dir, repo=repo, now=now)
    return {key: rec["verdict"] == "PASS" for key, rec in detailed.items()}


def qa_fail_shas_for_pr(
    verdicts_detailed: dict[tuple[str, int, str], dict[str, Any]],
    pr_number: int,
    reset_at: datetime | None = None,
    *,
    repo: str = DEFAULT_REPO,
) -> set[str]:
    """Return head_shas with a winning QA FAIL verdict for (repo, pr_number) since reset_at."""
    target_repo = repo.lower()
    fails: set[str] = set()
    for (verdict_repo, num, sha), rec in verdicts_detailed.items():
        if verdict_repo != target_repo or num != pr_number or rec.get("verdict") != "FAIL":
            continue
        dt = rec.get("_dt")
        if reset_at is not None and dt is not None and dt <= reset_at:
            continue
        fails.add(sha)
    return fails


def is_eligible_pr(
    pr: dict[str, Any],
    allowed_authors: tuple[str, ...] = ALLOWED_PR_AUTHORS,
    base_branch: str = DEFAULT_BASE_BRANCH,
) -> bool:
    """Return True when a PR is in scope for delegated dual-review gating."""
    if pr.get("draft", False):
        return False
    base_ref = (pr.get("base") or {}).get("ref") or ""
    if base_ref != base_branch:
        return False
    author = (pr.get("user") or {}).get("login") or ""
    return author in set(allowed_authors)


def unwrap_broker_response(payload: Any) -> Any:
    """Unwrap co_github.py api envelope {'body': ..., 'status': ...} and validate HTTP 2xx."""
    if isinstance(payload, dict) and "status" in payload and "body" in payload:
        status = payload["status"]
        if isinstance(status, bool) or not isinstance(status, int) or not (200 <= status <= 299):
            raise RuntimeError(f"Broker API returned HTTP {status}: {payload['body']}")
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


def broker_api_get_paginated(
    broker: Path,
    seat: str,
    endpoint: str,
    per_page: int = 100,
    max_pages: int = MAX_PAGINATION_PAGES,
) -> list[Any]:
    """Fetch all pages of a GitHub REST list endpoint via the seat broker."""
    items: list[Any] = []
    page = 1
    sep = "&" if "?" in endpoint else "?"
    while True:
        if page > max_pages:
            raise RuntimeError(f"Paginated GET {endpoint} exceeded {max_pages} pages")
        paged_endpoint = f"{endpoint}{sep}per_page={per_page}&page={page}"
        batch = broker_api_get(broker, seat, paged_endpoint)
        if not isinstance(batch, list):
            raise RuntimeError(f"Expected list response from {paged_endpoint}, got {type(batch).__name__}")
        items.extend(batch)
        if len(batch) < per_page:
            break
        page += 1
    return items


def broker_api_post(broker: Path, seat: str, endpoint: str, payload: dict[str, Any]) -> Any:
    with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False, encoding="utf-8") as tmp:
        json.dump(payload, tmp)
        tmp_path = Path(tmp.name)
    try:
        proc = subprocess.run(
            [sys.executable, str(broker), "api", seat, "POST", endpoint, "--input", str(tmp_path)],
            capture_output=True,
            text=True,
            check=False,
        )
        if proc.returncode != 0:
            raise RuntimeError(f"Broker POST {endpoint} failed ({proc.returncode}): {proc.stderr.strip()}")
        return unwrap_broker_response(json.loads(proc.stdout))
    finally:
        tmp_path.unlink(missing_ok=True)


def fetch_unresolved_threads(
    broker: Path,
    seat: str,
    repo: str,
    pr_number: int,
    max_pages: int = MAX_PAGINATION_PAGES,
) -> int:
    """Count unresolved review threads on a PR using GitHub GraphQL pagination."""
    owner, name = repo.split("/", 1)
    cursor: str | None = None
    seen_cursors: set[str] = set()
    pages = 0
    unresolved = 0
    while True:
        pages += 1
        if pages > max_pages:
            raise RuntimeError(f"GraphQL reviewThreads pagination exceeded {max_pages} pages for PR #{pr_number}")
        resp = broker_api_post(
            broker,
            seat,
            "/graphql",
            {
                "query": _GRAPHQL_THREADS_QUERY,
                "variables": {
                    "owner": owner,
                    "name": name,
                    "number": pr_number,
                    "after": cursor,
                },
            },
        )
        if isinstance(resp, dict) and resp.get("errors"):
            raise RuntimeError(f"GraphQL reviewThreads query failed for PR #{pr_number}: {resp['errors']}")
        pr_node = (((resp or {}).get("data") or {}).get("repository") or {}).get("pullRequest") or {}
        threads = pr_node.get("reviewThreads") if isinstance(pr_node, dict) else None
        if not isinstance(threads, dict):
            raise RuntimeError(f"Unexpected GraphQL reviewThreads payload for PR #{pr_number}")
        for node in threads.get("nodes") or []:
            if not node.get("isResolved", False):
                unresolved += 1
        page_info = threads.get("pageInfo") or {}
        if not page_info.get("hasNextPage"):
            break
        next_cursor = page_info.get("endCursor")
        if not isinstance(next_cursor, str) or not next_cursor.strip():
            raise RuntimeError(
                f"GraphQL reviewThreads returned hasNextPage=true with missing/blank endCursor for PR #{pr_number}"
            )
        if next_cursor in seen_cursors:
            raise RuntimeError(f"GraphQL reviewThreads returned repeated endCursor for PR #{pr_number}")
        seen_cursors.add(next_cursor)
        cursor = next_cursor
    return unresolved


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
    state_file = Path(args.state_file)
    alerted_keys, first_seen = load_gate_state(state_file)
    verdicts_detailed: dict[tuple[str, int, str], dict[str, Any]] = {}
    verdicts_error: str | None = None
    try:
        verdicts_detailed = load_qa_verdicts_detailed(Path(args.verdicts_dir), repo=args.repo, now=now)
    except Exception as exc:
        verdicts_error = str(exc)
        print(f"WARN: failed to load QA verdicts: {verdicts_error}", file=sys.stderr)
    pulls = broker_api_get_paginated(Path(args.broker), args.seat, f"/repos/{args.repo}/pulls?state=open")
    results: list[dict[str, Any]] = []
    repo_key = args.repo.lower()

    for pr in pulls:
        if not is_eligible_pr(pr):
            continue
        pr_number = int(pr["number"])
        head_sha = pr["head"]["sha"]
        alert_key = f"{args.repo}#{pr_number}:{head_sha}"

        raw_seen = first_seen.get(alert_key)
        pushed_at = parse_iso_optional(raw_seen)
        needs_save = False
        if pushed_at is None or pushed_at > now:
            pushed_at = now
            first_seen[alert_key] = now.isoformat().replace("+00:00", "Z")
            needs_save = True

        try:
            if needs_save:
                # Persist before broker/GraphQL fetches so transient failures never reset the 2h clock.
                save_gate_state(state_file, alerted_keys, first_seen)
            if verdicts_error is not None:
                raise RuntimeError(f"QA verdicts unavailable: {verdicts_error}")

            reviews = broker_api_get_paginated(Path(args.broker), args.seat, f"/repos/{args.repo}/pulls/{pr_number}/reviews")
            comments = broker_api_get_paginated(Path(args.broker), args.seat, f"/repos/{args.repo}/issues/{pr_number}/comments")
            unresolved_threads = fetch_unresolved_threads(Path(args.broker), args.seat, args.repo, pr_number)
            reset_at = latest_human_interaction_time(reviews, comments)
            qa_fails = qa_fail_shas_for_pr(verdicts_detailed, pr_number, reset_at=reset_at, repo=args.repo)
            qa_rec = verdicts_detailed.get((repo_key, pr_number, head_sha))
            qa_passed = qa_rec is not None and qa_rec.get("verdict") == "PASS"
            qa_failed = qa_rec is not None and qa_rec.get("verdict") == "FAIL"

            entry = evaluate_pr_state(
                pr_number=pr_number,
                head_sha=head_sha,
                pushed_at=pushed_at,
                reviews=reviews,
                now=now,
                repo=args.repo,
                qa_passed=qa_passed,
                qa_failed=qa_failed,
                writeup_posted=has_results_writeup(
                    comments,
                    head_sha=head_sha,
                    allowed_authors=ALLOWED_WRITEUP_AUTHORS,
                ),
                unresolved_threads=unresolved_threads,
                loop_count=count_fix_loops(reviews, comments=comments, qa_fail_shas=qa_fails),
                max_loops=args.max_loops,
                stale_after_seconds=args.stale_minutes * 60,
            )
            entry["title"] = pr.get("title") or ""
            entry["url"] = pr.get("html_url") or ""
            results.append(entry)
        except Exception as exc:
            print(f"WARN: PR #{pr_number} [{head_sha[:7]}] check failed: {exc}", file=sys.stderr)
            results.append({
                "repo": args.repo,
                "pr_number": pr_number,
                "head_sha": head_sha,
                "state": "CHECK_ERROR",
                "error": str(exc),
                "age_seconds": max(0, int((now - pushed_at).total_seconds())),
                "missing_reviewers": [],
                "loop_count": 0,
                "max_loops": args.max_loops,
                "unresolved_threads": 0,
                "alert_key": alert_key,
                "title": pr.get("title") or "",
                "url": pr.get("html_url") or "",
            })

    new_alerts = filter_new_alerts(results, alerted_keys)
    alert_errors = 0

    if args.notify_pr and new_alerts:
        for alert in new_alerts:
            missing_list = ", ".join(f"`{r}`" for r in alert["missing_reviewers"])
            hours = round(alert["age_seconds"] / 3600, 1)
            msg = (
                f"@JeffChurch22 **Stale dual-review alert** on PR #{alert['pr_number']} "
                f"(`{alert['head_sha'][:7]}`): {missing_list} has not submitted a decisive review after "
                f"**{hours}h**. Pausing fixes until both Griffin and Shaggy submit on this commit."
            )
            try:
                broker_post_comment(Path(args.broker), args.seat, args.repo, alert["pr_number"], msg)
                updated_keys = set(alerted_keys)
                updated_keys.add(alert["alert_key"])
                save_gate_state(state_file, updated_keys, first_seen)
                alerted_keys = updated_keys
            except Exception as exc:
                alert_errors += 1
                print(
                    f"WARN: stale alert post failed for PR #{alert['pr_number']} [{alert['head_sha'][:7]}]: {exc}",
                    file=sys.stderr,
                )

    if args.json:
        print(json.dumps({"checked_at": now.isoformat(), "results": results, "new_alerts": [a["alert_key"] for a in new_alerts]}, indent=2))
    else:
        for r in results:
            missing = ",".join(r["missing_reviewers"]) or "none"
            print(
                f"PR #{r['pr_number']} [{r['head_sha'][:7]}] {r['state']} "
                f"(age={r['age_seconds']//60}m, loops={r['loop_count']}/{r['max_loops']}, "
                f"threads={r['unresolved_threads']}, missing={missing})"
            )
    return 1 if (alert_errors or verdicts_error) else 0


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="Cyber Office dual-review gate checker.")
    sub = p.add_subparsers(dest="command", required=True)
    c = sub.add_parser("check", help="Check eligible open PRs for dual-review gate status.")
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
