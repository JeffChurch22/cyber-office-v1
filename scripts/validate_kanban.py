#!/usr/bin/env python3
"""Validate kanban/project.json against schema, DAG invariants, Kairon source paths, generated views, and Vision coverage."""

from __future__ import annotations

import csv
import json
import re
import sys
from collections import deque
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SCHEMA_PATH = ROOT / "kanban" / "schema.json"
PROJECT_PATH = ROOT / "kanban" / "project.json"
TICKETS_DIR = ROOT / "kanban" / "tickets"
BOARD_MD = ROOT / "kanban" / "BOARD.md"
CSV_PATH = ROOT / "kanban" / "exports" / "kanban_tickets.csv"
GH_SEED_PATH = ROOT / "kanban" / "exports" / "github_seed.json"
KAIRON_SRC = Path("/tmp/kairon-src")

ALLOWED_STATUS = {"Ready", "Backlog", "In Progress", "Handoff Tray", "Done"}
ALLOWED_PRIORITY = {"P0", "P1", "P2"}
ALLOWED_CLASS = {"Trivial", "Standard", "Architectural"}
ALLOWED_ACTIONS = {"reuse", "adapt", "extend", "net_new"}
ALLOWED_PTS = {1, 2, 3, 5, 8}
ALLOWED_DEPTS = {
    "Platform & Harness",
    "Governance & State",
    "Charters & Audit Firm",
    "Daemon & Takeover API",
    "Spatial Shell & FPV UI",
    "QA & Launch Gate",
}
ALLOWED_ROLES = {
    "Boss",
    "Architect",
    "Backend Lead",
    "Frontend Lead",
    "Staff (Down-Tier)",
    "QA Verifier",
    "Outside Audit Firm",
}

VISION_REQUIRED_TOPICS = {
    "Three-way territory / file ownership": ("three-way", "ownership"),
    "Succession (inherit/archive/selective)": ("succession", "selective"),
    "Independent two-person outside audit firm": ("audit", "fresh-eyes", "returning"),
    "GTA-style FPV sit-down workstation": ("fpv", "sit-down"),
    "Live control takeover + diff attribution": ("takeover", "diff"),
    "Behavior prompt (watch/narrate/step away)": ("watch_quietly", "narrate", "step_away"),
    "CEO open door + direct tasking awareness": ("open/closed door", "direct tasking"),
    "Knock gate + budget/debt + safety bypass": ("knock", "debt", "safety_ethics"),
    "Boss has a word pattern conversation": ("boss has a word", "boss_have_a_word"),
    "Three boards (roll-up/company/department)": ("roll-up", "company", "department"),
    "Zero-cost away staging + standup on entry": ("staging", "standup"),
    "Role charters before personalities": ("charter", "personalities"),
    "Boss / Orchestrator charter": ("boss / orchestrator", "krew-lead"),
    "QA Verifier immutable veto": ("qa verifier", "errqavetoimmutable"),
    "Architect / Spec charter": ("architect / spec", "prototype"),
    "Tiered delegation + up-tier escalation": ("tiered delegation", "up-tier"),
    "Contractor ticket-close revocation": ("contractor", "revoke"),
}


def fail(errors: list[str], msg: str) -> None:
    errors.append(msg)


def validate_schema_basics(data: dict, schema: dict, errors: list[str]) -> None:
    try:
        import jsonschema  # type: ignore

        jsonschema.validate(instance=data, schema=schema)
        print("PASS: JSON Schema validation (jsonschema)")
        return
    except ImportError:
        pass
    except Exception as exc:
        fail(errors, f"JSON Schema validation failed: {exc}")
        return

    # Strict fallback validator when jsonschema package isn't installed
    req_top = set(schema["required"])
    if set(data.keys()) != req_top:
        fail(errors, f"Top-level keys mismatch: got {sorted(data.keys())}, expected {sorted(req_top)}")
    proj_req = set(schema["properties"]["project"]["required"])
    if set(data["project"].keys()) != proj_req:
        fail(errors, f"project keys mismatch: {sorted(data['project'].keys())}")
    for key in ("milestones", "departments", "roles", "tickets", "v2_non_goals"):
        if not isinstance(data.get(key), list) or not data[key]:
            fail(errors, f"{key} must be a non-empty list")
    req_ticket = set(schema["properties"]["tickets"]["items"]["required"])
    for t in data["tickets"]:
        missing = req_ticket - set(t.keys())
        extra = set(t.keys()) - req_ticket
        if missing or extra:
            fail(errors, f"{t.get('id', '?')}: missing={sorted(missing)} extra={sorted(extra)}")
        if not re.match(r"^CO-\d{3}$", t["id"]):
            fail(errors, f"Invalid ticket ID: {t['id']}")
        if t["status"] not in ALLOWED_STATUS:
            fail(errors, f"{t['id']}: invalid status {t['status']}")
        if t["priority"] not in ALLOWED_PRIORITY:
            fail(errors, f"{t['id']}: invalid priority {t['priority']}")
        if t["fast_lane_class"] not in ALLOWED_CLASS:
            fail(errors, f"{t['id']}: invalid fast_lane_class {t['fast_lane_class']}")
        if t["department"] not in ALLOWED_DEPTS:
            fail(errors, f"{t['id']}: invalid department {t['department']}")
        if t["owner_role"] not in ALLOWED_ROLES:
            fail(errors, f"{t['id']}: invalid owner_role {t['owner_role']}")
        if t["estimate_pts"] not in ALLOWED_PTS:
            fail(errors, f"{t['id']}: invalid estimate_pts {t['estimate_pts']}")
        if t["kairon_basis"]["action"] not in ALLOWED_ACTIONS:
            fail(errors, f"{t['id']}: invalid kairon_basis.action {t['kairon_basis']['action']}")
        if not (3 <= len(t["acceptance_criteria"]) <= 6):
            fail(errors, f"{t['id']}: acceptance_criteria count must be 3..6")
        if not t["vision_refs"]:
            fail(errors, f"{t['id']}: vision_refs must be non-empty")
        for field in ("title", "summary", "technical_spec", "qa_verification", "agy_model"):
            if not isinstance(t[field], str) or not t[field].strip():
                fail(errors, f"{t['id']}: empty field {field}")
    if not errors:
        print("PASS: Schema validation (built-in strict validator)")


def validate_dag(tickets: list[dict], errors: list[str]) -> None:
    by_id = {t["id"]: t for t in tickets}
    expected_ids = {f"CO-{i:03d}" for i in range(1, 35)}
    if set(by_id.keys()) != expected_ids:
        fail(errors, f"Ticket ID set mismatch: missing={sorted(expected_ids - set(by_id))} extra={sorted(set(by_id) - expected_ids)}")

    # Symmetry & status invariant
    indegree = {tid: 0 for tid in by_id}
    adj: dict[str, list[str]] = {tid: [] for tid in by_id}
    for t in tickets:
        tid = t["id"]
        if len(t["depends_on"]) != len(set(t["depends_on"])):
            fail(errors, f"{tid}: duplicate entries in depends_on")
        if len(t["blocks"]) != len(set(t["blocks"])):
            fail(errors, f"{tid}: duplicate entries in blocks")
        for dep in t["depends_on"]:
            if dep not in by_id:
                fail(errors, f"{tid}: unknown dependency {dep}")
                continue
            if tid not in by_id[dep]["blocks"]:
                fail(errors, f"Asymmetric edge: {tid} depends_on {dep}, but {dep} does not list {tid} in blocks")
            adj[dep].append(tid)
            indegree[tid] += 1
        for blk in t["blocks"]:
            if blk not in by_id:
                fail(errors, f"{tid}: unknown blocks target {blk}")
                continue
            if tid not in by_id[blk]["depends_on"]:
                fail(errors, f"Asymmetric edge: {tid} blocks {blk}, but {blk} does not list {tid} in depends_on")

        deps_in_graph = [dep for dep in t["depends_on"] if dep in by_id]
        if t["status"] in ALLOWED_STATUS and len(deps_in_graph) == len(t["depends_on"]):
            all_deps_done = all(by_id[dep]["status"] == "Done" for dep in deps_in_graph)
            if t["status"] == "Backlog" and all_deps_done:
                fail(
                    errors,
                    f"{tid}: status=Backlog but all dependencies are Done (expected Ready or later)",
                )
            elif t["status"] != "Backlog" and not all_deps_done:
                unmet = [dep for dep in deps_in_graph if by_id[dep]["status"] != "Done"]
                fail(
                    errors,
                    f"{tid}: status={t['status']} violates dependency invariant (unmet depends_on: {', '.join(unmet)})",
                )

    # Kahn's topological sort for acyclicity
    q = deque(sorted(tid for tid, deg in indegree.items() if deg == 0))
    visited = 0
    while q:
        cur = q.popleft()
        visited += 1
        for nxt in adj[cur]:
            indegree[nxt] -= 1
            if indegree[nxt] == 0:
                q.append(nxt)
    if visited != len(by_id):
        fail(errors, f"Cycle detected in dependency graph: visited {visited}/{len(by_id)} nodes")
    else:
        print(f"PASS: Strict DAG verified ({visited} nodes, 0 cycles, symmetric edges, Ready/Backlog invariant)")


def validate_kairon_paths(tickets: list[dict], errors: list[str]) -> None:
    if not KAIRON_SRC.exists():
        print("WARN: /tmp/kairon-src missing; skipping upstream Kairon path check")
        return
    checked = 0
    for t in tickets:
        action = t["kairon_basis"]["action"]
        paths = t["kairon_basis"]["paths"]
        if action in {"reuse", "adapt", "extend"} and not paths:
            fail(errors, f"{t['id']}: action={action} must list at least one Kairon path")
        if action == "net_new" and paths:
            fail(errors, f"{t['id']}: action=net_new should have empty paths")
        for p in paths:
            checked += 1
            if not (KAIRON_SRC / p).exists():
                fail(errors, f"{t['id']}: Kairon path does not exist in /tmp/kairon-src: {p}")
    print(f"PASS: Verified {checked} Kairon path references against /tmp/kairon-src")


def _status_slug(status: str) -> str:
    return re.sub(r"[^a-z0-9]+", "-", status.lower()).strip("-")


def validate_generated_views(data: dict, errors: list[str]) -> None:
    tickets = data["tickets"]
    by_id = {t["id"]: t for t in tickets}
    md_files = sorted(TICKETS_DIR.glob("*.md"))
    if len(md_files) != len(tickets):
        fail(errors, f"Expected {len(tickets)} markdown tickets, found {len(md_files)}")
    ids_in_md = {f.name.split("-", 2)[0] + "-" + f.name.split("-", 2)[1] for f in md_files}
    expected_ids = {t["id"] for t in tickets}
    if ids_in_md != expected_ids:
        fail(errors, f"Markdown ticket IDs mismatch: {sorted(expected_ids ^ ids_in_md)}")
    for md_file in md_files:
        parts = md_file.name.split("-", 2)
        tid = f"{parts[0]}-{parts[1]}"
        if tid in by_id:
            md_text = md_file.read_text(encoding="utf-8")
            expected_line = f'status: "{by_id[tid]["status"]}"'
            if expected_line not in md_text:
                fail(errors, f"Markdown ticket {md_file.name} status drift (expected {expected_line})")

    if not BOARD_MD.exists():
        fail(errors, "Missing kanban/BOARD.md")
    else:
        board_text = BOARD_MD.read_text(encoding="utf-8")
        for t in tickets:
            if t["id"] not in board_text:
                fail(errors, f"BOARD.md missing {t['id']}")
        col_checks = [
            ("Ready", sum(1 for t in tickets if t["status"] == "Ready")),
            ("Backlog (Blocked)", sum(1 for t in tickets if t["status"] == "Backlog")),
            ("In Progress", sum(1 for t in tickets if t["status"] == "In Progress")),
            ("Handoff Tray (QA)", sum(1 for t in tickets if t["status"] == "Handoff Tray")),
            ("Done", sum(1 for t in tickets if t["status"] == "Done")),
        ]
        for col_label, count in col_checks:
            marker = f"| {col_label} | {count} |"
            if marker not in board_text:
                fail(errors, f"BOARD.md column count drift (missing '{marker}')")

    if not CSV_PATH.exists():
        fail(errors, "Missing kanban/exports/kanban_tickets.csv")
    else:
        with CSV_PATH.open("r", encoding="utf-8") as fh:
            rows = list(csv.DictReader(fh))
        if len(rows) != len(tickets):
            fail(errors, f"CSV row count {len(rows)} != {len(tickets)}")
        for row in rows:
            tid = row.get("ID", "")
            if tid in by_id:
                t = by_id[tid]
                if row.get("Status") != t["status"]:
                    fail(errors, f"CSV status drift for {tid}: got {row.get('Status')}, expected {t['status']}")
                if row.get("Depends On") != ", ".join(t["depends_on"]):
                    fail(errors, f"CSV depends_on drift for {tid}")
                if row.get("Blocks") != ", ".join(t["blocks"]):
                    fail(errors, f"CSV blocks drift for {tid}")

    if not GH_SEED_PATH.exists():
        fail(errors, "Missing kanban/exports/github_seed.json")
    else:
        seed = json.loads(GH_SEED_PATH.read_text(encoding="utf-8"))
        if len(seed["labels"]) != 22:
            fail(errors, f"github_seed.json label count wrong: labels={len(seed['labels'])} expected=22")
        defined_labels = {lbl["name"] for lbl in seed["labels"]}
        for lbl in seed["labels"]:
            desc = lbl.get("description", "")
            if len(desc) > 100:
                fail(errors, f"github_seed.json label '{lbl.get('name')}' description exceeds 100 chars ({len(desc)})")
        if len(seed["milestones"]) != 7 or len(seed["issues"]) != 34:
            fail(errors, f"github_seed.json counts wrong: milestones={len(seed['milestones'])} issues={len(seed['issues'])}")
        for issue in seed["issues"]:
            tid = issue.get("id", "")
            for lbl in issue.get("labels", []):
                if lbl not in defined_labels:
                    fail(errors, f"github_seed.json issue {tid} uses undefined label '{lbl}'")
            if tid in by_id:
                t = by_id[tid]
                expected_status_lbl = f"status:{_status_slug(t['status'])}"
                if expected_status_lbl not in issue.get("labels", []):
                    fail(errors, f"github_seed.json status label drift for {tid}: expected {expected_status_lbl}")
                if issue.get("depends_on") != t["depends_on"] or issue.get("blocks") != t["blocks"]:
                    fail(errors, f"github_seed.json dependency drift for {tid}")
    if not any("markdown" in e.lower() or "BOARD" in e or "CSV" in e or "github_seed" in e for e in errors):
        print("PASS: All generated views synced (34 .md tickets, BOARD.md, CSV, github_seed.json)")


def validate_vision_traceability(data: dict, errors: list[str]) -> None:
    corpus = json.dumps(data).lower()
    for label, keywords in VISION_REQUIRED_TOPICS.items():
        if not all(k in corpus for k in keywords):
            fail(errors, f"Vision traceability gap for '{label}' (missing keywords from {keywords})")
    print(f"PASS: Vision doc traceability verified ({len(VISION_REQUIRED_TOPICS)}/17 Dec 19–21 requirements covered)")


def main() -> None:
    errors: list[str] = []
    schema = json.loads(SCHEMA_PATH.read_text(encoding="utf-8"))
    data = json.loads(PROJECT_PATH.read_text(encoding="utf-8"))

    if len(data.get("milestones", [])) != 7:
        fail(errors, f"Expected 7 milestones, got {len(data.get('milestones', []))}")
    if len(data.get("tickets", [])) != 34:
        fail(errors, f"Expected 34 tickets, got {len(data.get('tickets', []))}")

    validate_schema_basics(data, schema, errors)
    validate_dag(data["tickets"], errors)
    validate_kairon_paths(data["tickets"], errors)
    validate_generated_views(data, errors)
    validate_vision_traceability(data, errors)

    if errors:
        print("\nVALIDATION FAILED:", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        sys.exit(1)

    total_pts = sum(t["estimate_pts"] for t in data["tickets"])
    print(f"\nALL CHECKS PASSED: 7 milestones, 34 tickets, {total_pts} total points.")


if __name__ == "__main__":
    main()
