#!/usr/bin/env python3
"""Unit tests for scripts/generate_views.py and scripts/validate_kanban.py."""

from __future__ import annotations

import copy
import json
import sys
import unittest
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

import generate_views  # noqa: E402
import validate_kanban  # noqa: E402


def _load_project() -> dict:
    return json.loads(validate_kanban.PROJECT_PATH.read_text(encoding="utf-8"))


def _make_progressed_tickets() -> list[dict]:
    tickets = copy.deepcopy(_load_project()["tickets"])
    by_id = {t["id"]: t for t in tickets}
    for i in range(1, 9):
        by_id[f"CO-{i:03d}"]["status"] = "Done"
    for i in range(9, 13):
        by_id[f"CO-{i:03d}"]["status"] = "Ready"
    for i in range(13, 35):
        by_id[f"CO-{i:03d}"]["status"] = "Backlog"
    if "CO-009" not in by_id["CO-015"]["depends_on"]:
        by_id["CO-015"]["depends_on"] = sorted(by_id["CO-015"]["depends_on"] + ["CO-009"])
    if "CO-015" not in by_id["CO-009"]["blocks"]:
        by_id["CO-009"]["blocks"] = sorted(by_id["CO-009"]["blocks"] + ["CO-015"])
    return tickets


def _sample_data_with_all_statuses() -> tuple[dict, dict[str, str]]:
    base = {
        "project": {
            "name": "Test Office",
            "version": "1.0.0",
            "source_vision_doc": "vision.md",
            "basis_repo": "https://example.com/repo",
            "basis_license": "MIT",
            "runtime_target": "local",
            "v1_definition_of_done": "done",
            "created_at": "2026-12-27",
        },
        "v2_non_goals": ["later"],
        "milestones": [
            {"id": "M0", "title": "Foundation", "goal": "Goal 0", "exit_gate": "Gate 0"},
            {"id": "M1", "title": "Next", "goal": "Goal 1", "exit_gate": "Gate 1"},
        ],
        "departments": [
            {"name": "Platform & Harness", "lead_role": "Backend Lead", "description": "Platform work."},
        ],
        "roles": [],
        "tickets": [
            {
                "id": "CO-001",
                "title": "Done Ticket",
                "milestone": "M0",
                "department": "Platform & Harness",
                "status": "Done",
                "priority": "P0",
                "fast_lane_class": "Standard",
                "owner_role": "Backend Lead",
                "agy_model": "gemini-4-neon-high",
                "estimate_pts": 2,
                "kairon_basis": {"action": "reuse", "paths": ["cmd/kairon"]},
                "vision_refs": ["ref"],
                "summary": "Summary for done ticket.",
                "technical_spec": "Spec for done ticket.",
                "acceptance_criteria": ["a", "b", "c"],
                "qa_verification": "Run tests.",
                "depends_on": [],
                "blocks": ["CO-002", "CO-003", "CO-004"],
            },
            {
                "id": "CO-002",
                "title": "In Progress Ticket",
                "milestone": "M0",
                "department": "Platform & Harness",
                "status": "In Progress",
                "priority": "P0",
                "fast_lane_class": "Standard",
                "owner_role": "Backend Lead",
                "agy_model": "gemini-4-neon-high",
                "estimate_pts": 3,
                "kairon_basis": {"action": "adapt", "paths": ["cmd/kairon"]},
                "vision_refs": ["ref"],
                "summary": "Summary for active ticket.",
                "technical_spec": "Spec for active ticket.",
                "acceptance_criteria": ["a", "b", "c"],
                "qa_verification": "Run tests.",
                "depends_on": ["CO-001"],
                "blocks": ["CO-005"],
            },
            {
                "id": "CO-003",
                "title": "Handoff Ticket",
                "milestone": "M1",
                "department": "Platform & Harness",
                "status": "Handoff Tray",
                "priority": "P0",
                "fast_lane_class": "Standard",
                "owner_role": "Backend Lead",
                "agy_model": "gemini-4-neon-high",
                "estimate_pts": 3,
                "kairon_basis": {"action": "extend", "paths": ["cmd/kairon"]},
                "vision_refs": ["ref"],
                "summary": "Summary for handoff ticket.",
                "technical_spec": "Spec for handoff ticket.",
                "acceptance_criteria": ["a", "b", "c"],
                "qa_verification": "Run tests.",
                "depends_on": ["CO-001"],
                "blocks": [],
            },
            {
                "id": "CO-004",
                "title": "Ready Ticket",
                "milestone": "M1",
                "department": "Platform & Harness",
                "status": "Ready",
                "priority": "P1",
                "fast_lane_class": "Standard",
                "owner_role": "Backend Lead",
                "agy_model": "gemini-4-neon-high",
                "estimate_pts": 2,
                "kairon_basis": {"action": "net_new", "paths": []},
                "vision_refs": ["ref"],
                "summary": "Summary for ready ticket.",
                "technical_spec": "Spec for ready ticket.",
                "acceptance_criteria": ["a", "b", "c"],
                "qa_verification": "Run tests.",
                "depends_on": ["CO-001"],
                "blocks": [],
            },
            {
                "id": "CO-005",
                "title": "Backlog Ticket",
                "milestone": "M1",
                "department": "Platform & Harness",
                "status": "Backlog",
                "priority": "P2",
                "fast_lane_class": "Standard",
                "owner_role": "Backend Lead",
                "agy_model": "gemini-4-neon-high",
                "estimate_pts": 1,
                "kairon_basis": {"action": "net_new", "paths": []},
                "vision_refs": ["ref"],
                "summary": "Summary for backlog ticket.",
                "technical_spec": "Spec for backlog ticket.",
                "acceptance_criteria": ["a", "b", "c"],
                "qa_verification": "Run tests.",
                "depends_on": ["CO-002"],
                "blocks": [],
            },
        ],
    }
    ticket_files = {
        t["id"]: f'{t["id"]}-{generate_views.slugify(t["title"])}.md'
        for t in base["tickets"]
    }
    return base, ticket_files


class KanbanScriptsTest(unittest.TestCase):
    def test_validate_dag_accepts_done_and_unblocked_ready(self) -> None:
        tickets = _make_progressed_tickets()
        errors: list[str] = []
        validate_kanban.validate_dag(tickets, errors)
        self.assertEqual(errors, [])

    def test_validate_dag_rejects_stale_backlog_when_deps_done(self) -> None:
        tickets = _make_progressed_tickets()
        for t in tickets:
            if t["id"] == "CO-009":
                t["status"] = "Backlog"
        errors: list[str] = []
        validate_kanban.validate_dag(tickets, errors)
        self.assertTrue(
            any("CO-009" in e and "Backlog" in e for e in errors),
            f"expected stale Backlog error for CO-009, got {errors}",
        )

    def test_validate_dag_rejects_ready_or_done_with_unmet_deps(self) -> None:
        tickets = _make_progressed_tickets()
        for t in tickets:
            if t["id"] == "CO-013":
                t["status"] = "Ready"
            if t["id"] == "CO-015":
                t["status"] = "Done"
        errors: list[str] = []
        validate_kanban.validate_dag(tickets, errors)
        self.assertTrue(
            any("CO-013" in e for e in errors),
            f"expected unmet dependency error for CO-013, got {errors}",
        )
        self.assertTrue(
            any("CO-015" in e for e in errors),
            f"expected unmet dependency error for CO-015, got {errors}",
        )

    def test_render_board_md_reflects_done_and_active_statuses(self) -> None:
        data, ticket_files = _sample_data_with_all_statuses()
        board = generate_views.render_board_md(data, ticket_files)
        self.assertIn("| Done | 1 | `CO-001` |", board)
        self.assertIn("| In Progress | 1 | `CO-002` |", board)
        self.assertIn("| Handoff Tray (QA) | 1 | `CO-003` |", board)
        self.assertIn("| Ready | 1 | `CO-004` |", board)
        self.assertIn("| Backlog (Blocked) | 1 | `CO-005` |", board)
        self.assertIn("| Milestone | Title | Tickets | Points | Done | Ready | Backlog | Exit Gate |", board)
        self.assertIn("| `M0` | Foundation | 2 | 5 | 1 | 0 | 0 | Gate 0 |", board)

    def test_build_github_seed_defines_all_status_labels(self) -> None:
        data, ticket_files = _sample_data_with_all_statuses()
        seed = generate_views.build_github_seed(data, ticket_files)
        defined = {lbl["name"] for lbl in seed["labels"]}
        for expected in (
            "status:ready",
            "status:backlog",
            "status:in-progress",
            "status:handoff-tray",
            "status:done",
        ):
            self.assertIn(expected, defined)
        for issue in seed["issues"]:
            for lbl in issue["labels"]:
                self.assertIn(lbl, defined, f"issue {issue['id']} uses undefined label {lbl}")


if __name__ == "__main__":
    unittest.main()
