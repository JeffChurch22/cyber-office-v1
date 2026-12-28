#!/usr/bin/env python3
"""Generate Markdown ticket files, BOARD.md, CSV export, and GitHub seed JSON from kanban/project.json."""

from __future__ import annotations

import csv
import json
import re
from collections import defaultdict
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PROJECT_JSON = ROOT / "kanban" / "project.json"
TICKETS_DIR = ROOT / "kanban" / "tickets"
BOARD_MD = ROOT / "kanban" / "BOARD.md"
EXPORTS_DIR = ROOT / "kanban" / "exports"
CSV_PATH = EXPORTS_DIR / "kanban_tickets.csv"
GH_SEED_PATH = EXPORTS_DIR / "github_seed.json"


def slugify(text: str) -> str:
    slug = text.lower()
    slug = re.sub(r"[^a-z0-9]+", "-", slug).strip("-")
    return slug[:64].rstrip("-")


def yaml_quote(val: str) -> str:
    escaped = val.replace("\\", "\\\\").replace('"', '\\"')
    return f'"{escaped}"'


def _render_ticket_sections(ticket: dict) -> list[str]:
    kpaths = ticket["kairon_basis"]["paths"]
    deps_str = ", ".join(f"`{d}`" for d in ticket["depends_on"]) if ticket["depends_on"] else "None"
    blocks_str = ", ".join(f"`{b}`" for b in ticket["blocks"]) if ticket["blocks"] else "None"

    lines = [
        f'**Owner:** {ticket["owner_role"]} | **Model:** `{ticket["agy_model"]}` | **Size:** {ticket["estimate_pts"]} pts  ',
        f"**Depends on:** {deps_str} | **Unblocks:** {blocks_str}",
        "",
        "## What we're building",
        "",
        ticket["summary"],
        "",
        "## How it works",
        "",
        ticket["technical_spec"],
        "",
    ]
    if kpaths:
        lines.extend(["## Existing code to build on", ""])
        for p in kpaths:
            lines.append(f"- `{p}`")
        lines.append("")

    lines.extend(["## Done when", ""])
    for ac in ticket["acceptance_criteria"]:
        lines.append(f"- [ ] {ac}")

    lines.extend([
        "",
        "## How to test",
        "",
        ticket["qa_verification"],
        "",
        "<details>",
        "<summary>Vision notes</summary>",
        "",
    ])
    for ref in ticket["vision_refs"]:
        lines.append(f"- {ref}")
    lines.extend(["</details>", ""])
    return lines


def render_issue_body(ticket: dict) -> str:
    return "\n".join(_render_ticket_sections(ticket))


def render_ticket_md(ticket: dict, milestone_titles: dict[str, str]) -> str:
    deps_yaml = "[" + ", ".join(yaml_quote(d) for d in ticket["depends_on"]) + "]"
    blocks_yaml = "[" + ", ".join(yaml_quote(b) for b in ticket["blocks"]) + "]"
    kpaths = ticket["kairon_basis"]["paths"]
    kpaths_yaml = "[" + ", ".join(yaml_quote(p) for p in kpaths) + "]"

    lines = [
        "---",
        f'id: {yaml_quote(ticket["id"])}',
        f'title: {yaml_quote(ticket["title"])}',
        f'milestone: {yaml_quote(ticket["milestone"])}',
        f'department: {yaml_quote(ticket["department"])}',
        f'status: {yaml_quote(ticket["status"])}',
        f'priority: {yaml_quote(ticket["priority"])}',
        f'fast_lane_class: {yaml_quote(ticket["fast_lane_class"])}',
        f'owner_role: {yaml_quote(ticket["owner_role"])}',
        f'agy_model: {yaml_quote(ticket["agy_model"])}',
        f'estimate_pts: {ticket["estimate_pts"]}',
        f'kairon_action: {yaml_quote(ticket["kairon_basis"]["action"])}',
        f"kairon_paths: {kpaths_yaml}",
        f"depends_on: {deps_yaml}",
        f"blocks: {blocks_yaml}",
        "---",
        "",
        f'# {ticket["id"]}: {ticket["title"]}',
        "",
    ]
    lines.extend(_render_ticket_sections(ticket))
    return "\n".join(lines)


def render_board_md(data: dict, ticket_files: dict[str, str]) -> str:
    tickets = data["tickets"]
    milestones = data["milestones"]
    departments = data["departments"]
    total_pts = sum(t["estimate_pts"] for t in tickets)
    ready_tickets = [t for t in tickets if t["status"] == "Ready"]
    backlog_tickets = [t for t in tickets if t["status"] == "Backlog"]
    in_progress_tickets = [t for t in tickets if t["status"] == "In Progress"]
    handoff_tickets = [t for t in tickets if t["status"] == "Handoff Tray"]
    done_tickets = [t for t in tickets if t["status"] == "Done"]

    lines = [
        f'# {data["project"]["name"]} — Kanban Boards',
        "",
        "> Generated deterministically from `kanban/project.json`. Do not edit by hand.",
        "",
        f'**Basis:** {data["project"]["basis_repo"]} ({data["project"]["basis_license"]})  ',
        f'**Runtime:** {data["project"]["runtime_target"]}  ',
        f'**Total Scope:** {len(tickets)} tickets · {total_pts} pts · {len(milestones)} milestones · {len(departments)} departments',
        "",
        "## 1. Commons Summary Roll-Up",
        "",
        "| Milestone | Title | Tickets | Points | Done | Ready | Backlog | Exit Gate |",
        "| :--- | :--- | ---: | ---: | ---: | ---: | ---: | :--- |",
    ]
    for m in milestones:
        mt = [t for t in tickets if t["milestone"] == m["id"]]
        pts = sum(t["estimate_pts"] for t in mt)
        done = sum(1 for t in mt if t["status"] == "Done")
        rdy = sum(1 for t in mt if t["status"] == "Ready")
        blk = sum(1 for t in mt if t["status"] == "Backlog")
        lines.append(f'| `{m["id"]}` | {m["title"]} | {len(mt)} | {pts} | {done} | {rdy} | {blk} | {m["exit_gate"]} |')

    # Kairon breakdown
    by_action: dict[str, list[dict]] = defaultdict(list)
    for t in tickets:
        by_action[t["kairon_basis"]["action"]].append(t)
    lines.extend([
        "",
        "### Kairon Reuse Breakdown",
        "",
        "| Action | Tickets | Points |",
        "| :--- | ---: | ---: |",
    ])
    for act in ["reuse", "adapt", "extend", "net_new"]:
        grp = by_action.get(act, [])
        lines.append(f"| `{act}` | {len(grp)} | {sum(x['estimate_pts'] for x in grp)} |")

    # Ready queue
    lines.extend(["", "## 2. Ready Queue (Unblocked Now)", ""])
    for t in ready_tickets:
        fn = ticket_files[t["id"]]
        lines.append(f'- **[{t["id"]}](tickets/{fn})** — {t["title"]} (`{t["milestone"]}`, {t["owner_role"]}, `{t["agy_model"]}`, {t["estimate_pts"]} pts)')

    # Whole company board
    lines.extend([
        "",
        "## 3. Whole Company Board",
        "",
        "| Column | Count | Tickets |",
        "| :--- | ---: | :--- |",
        f'| Ready | {len(ready_tickets)} | ' + (", ".join(f'`{t["id"]}`' for t in ready_tickets) or "—") + " |",
        f'| Backlog (Blocked) | {len(backlog_tickets)} | ' + (", ".join(f'`{t["id"]}`' for t in backlog_tickets) or "—") + " |",
        f'| In Progress | {len(in_progress_tickets)} | ' + (", ".join(f'`{t["id"]}`' for t in in_progress_tickets) or "—") + " |",
        f'| Handoff Tray (QA) | {len(handoff_tickets)} | ' + (", ".join(f'`{t["id"]}`' for t in handoff_tickets) or "—") + " |",
        f'| Done | {len(done_tickets)} | ' + (", ".join(f'`{t["id"]}`' for t in done_tickets) or "—") + " |",
        "",
        "### Full Ticket Index",
        "",
        "| ID | Title | Milestone | Department | Priority | Class | Role | `agy` Model | Pts | Depends On |",
        "| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---: | :--- |",
    ])
    for t in tickets:
        fn = ticket_files[t["id"]]
        deps = ", ".join(t["depends_on"]) if t["depends_on"] else "—"
        lines.append(
            f'| [{t["id"]}](tickets/{fn}) | {t["title"]} | `{t["milestone"]}` | {t["department"]} | '
            f'`{t["priority"]}` | `{t["fast_lane_class"]}` | {t["owner_role"]} | `{t["agy_model"]}` | '
            f'{t["estimate_pts"]} | {deps} |'
        )

    # Department boards
    lines.extend(["", "## 4. Department Boards", ""])
    for d in departments:
        dt = [t for t in tickets if t["department"] == d["name"]]
        lines.extend([
            f'### {d["name"]} (Lead: {d["lead_role"]})',
            "",
            d["description"],
            "",
            "| ID | Title | Status | Priority | Pts | Model |",
            "| :--- | :--- | :--- | :--- | ---: | :--- |",
        ])
        for t in dt:
            fn = ticket_files[t["id"]]
            lines.append(
                f'| [{t["id"]}](tickets/{fn}) | {t["title"]} | `{t["status"]}` | `{t["priority"]}` | '
                f'{t["estimate_pts"]} | `{t["agy_model"]}` |'
            )
        lines.append("")

    # Explicit v2 non-goals
    lines.extend(["## 5. Explicit v2 Non-Goals (Out of Scope for v1)", ""])
    for ng in data["v2_non_goals"]:
        lines.append(f"- {ng}")
    lines.append("")
    return "\n".join(lines)


def gh_label_desc(text: str, limit: int = 100) -> str:
    if len(text) <= limit:
        return text
    return text[: limit - 3].rstrip(" ,;.") + "..."


def build_github_seed(data: dict, ticket_files: dict[str, str]) -> dict:
    labels = [
        {"name": "cyber-office-v1", "color": "1D76DB", "description": gh_label_desc("Cyber Office Spatial OS v1 scope")},
        {"name": "priority:P0", "color": "B60205", "description": gh_label_desc("Critical path / blocker for v1")},
        {"name": "priority:P1", "color": "D93F0B", "description": gh_label_desc("Important v1 capability")},
        {"name": "priority:P2", "color": "FBCA04", "description": gh_label_desc("Deferrable v1 enhancement")},
        {"name": "class:Trivial", "color": "C2E0C6", "description": gh_label_desc("Fast-lane trivial ticket")},
        {"name": "class:Standard", "color": "BFD4F2", "description": gh_label_desc("Standard ticket")},
        {"name": "class:Architectural", "color": "5319E7", "description": gh_label_desc("Requires Architect spec / ADR")},
        {"name": "status:ready", "color": "0E8A16", "description": gh_label_desc("Unblocked and ready to start")},
        {"name": "status:backlog", "color": "EDEDED", "description": gh_label_desc("Blocked by upstream dependencies")},
        {"name": "status:in-progress", "color": "FBCA04", "description": gh_label_desc("Actively being implemented")},
        {"name": "status:handoff-tray", "color": "5319E7", "description": gh_label_desc("Submitted to QA Handoff Tray")},
        {"name": "status:done", "color": "1A7F37", "description": gh_label_desc("Merged to main")},
        {"name": "kairon:reuse", "color": "006B75", "description": gh_label_desc("Reuses jbrinkman/kairon directly")},
        {"name": "kairon:adapt", "color": "0052CC", "description": gh_label_desc("Adapts jbrinkman/kairon seam to agy")},
        {"name": "kairon:extend", "color": "1D76DB", "description": gh_label_desc("Extends jbrinkman/kairon module")},
        {"name": "kairon:net_new", "color": "6F42C1", "description": gh_label_desc("Net-new Cyber Office module")},
    ]
    dept_colors = {
        "Platform & Harness": "0E8A16",
        "Governance & State": "D93F0B",
        "Charters & Audit Firm": "5319E7",
        "Daemon & Takeover API": "1D76DB",
        "Spatial Shell & FPV UI": "E99695",
        "QA & Launch Gate": "006B75",
    }
    for d in data["departments"]:
        labels.append({
            "name": f'dept:{slugify(d["name"])}',
            "color": dept_colors.get(d["name"], "BFDADC"),
            "description": gh_label_desc(d["description"]),
        })

    milestones = [
        {"id": m["id"], "title": f'{m["id"]}: {m["title"]}', "description": f'{m["goal"]}\n\nExit gate: {m["exit_gate"]}'}
        for m in data["milestones"]
    ]
    milestone_titles = {m["id"]: m["title"] for m in data["milestones"]}

    issues = []
    for t in data["tickets"]:
        dept_label = f'dept:{slugify(t["department"])}'
        issue_labels = [
            "cyber-office-v1",
            f'priority:{t["priority"]}',
            f'class:{t["fast_lane_class"]}',
            f'status:{slugify(t["status"])}',
            f'kairon:{t["kairon_basis"]["action"]}',
            dept_label,
        ]
        issues.append({
            "id": t["id"],
            "title": f'[{t["id"]}] {t["title"]}',
            "milestone_id": t["milestone"],
            "labels": issue_labels,
            "depends_on": t["depends_on"],
            "blocks": t["blocks"],
            "body": render_issue_body(t),
            "ticket_file": f'kanban/tickets/{ticket_files[t["id"]]}',
        })

    return {
        "project": data["project"]["name"],
        "version": data["project"]["version"],
        "labels": labels,
        "milestones": milestones,
        "issues": issues,
    }


def main() -> None:
    data = json.loads(PROJECT_JSON.read_text(encoding="utf-8"))
    TICKETS_DIR.mkdir(parents=True, exist_ok=True)
    EXPORTS_DIR.mkdir(parents=True, exist_ok=True)

    # Clear stale ticket files
    for old in TICKETS_DIR.glob("*.md"):
        old.unlink()

    milestone_titles = {m["id"]: m["title"] for m in data["milestones"]}
    ticket_files: dict[str, str] = {}

    for ticket in data["tickets"]:
        filename = f'{ticket["id"]}-{slugify(ticket["title"])}.md'
        ticket_files[ticket["id"]] = filename
        (TICKETS_DIR / filename).write_text(render_ticket_md(ticket, milestone_titles), encoding="utf-8", newline="\n")

    # BOARD.md
    BOARD_MD.write_text(render_board_md(data, ticket_files), encoding="utf-8", newline="\n")

    # CSV export
    with CSV_PATH.open("w", newline="", encoding="utf-8") as fh:
        writer = csv.writer(fh, lineterminator="\n")
        writer.writerow([
            "ID", "Title", "Milestone", "Department", "Status", "Priority",
            "Fast-Lane Class", "Owner Role", "agy Model", "Estimate Pts",
            "Kairon Action", "Kairon Paths", "Depends On", "Blocks",
            "Vision Refs", "Summary", "QA Verification",
        ])
        for t in data["tickets"]:
            writer.writerow([
                t["id"], t["title"], t["milestone"], t["department"], t["status"],
                t["priority"], t["fast_lane_class"], t["owner_role"], t["agy_model"],
                t["estimate_pts"], t["kairon_basis"]["action"],
                "; ".join(t["kairon_basis"]["paths"]),
                ", ".join(t["depends_on"]), ", ".join(t["blocks"]),
                "; ".join(t["vision_refs"]), t["summary"], t["qa_verification"],
            ])

    # GitHub seed JSON
    seed = build_github_seed(data, ticket_files)
    GH_SEED_PATH.write_text(json.dumps(seed, indent=2) + "\n", encoding="utf-8", newline="\n")

    print(f"Generated {len(ticket_files)} ticket markdown files, BOARD.md, kanban_tickets.csv, and github_seed.json")


if __name__ == "__main__":
    main()
