# Virtual Office Spatial OS v1 — Kanban Project

A self-contained, single-source-of-truth Kanban project breaking down **Virtual Office Spatial OS v1** (from `VIRTUAL-OFFICE-SPATIAL-OS-VISION.md`, Dec 19–21, 2026) on top of **`jbrinkman/kairon`** (formerly `jbrinkman/kiro-krew`, MIT License), running on existing Antigravity plan quota via unmodified `agy` CLI (`agy -p`, `stream-json`, and `agy acp`).

## v1 Definition of Done

A solo CEO (Jeff) can run `kairon office up`, open the PC-first WebXR-ready 3D office shell, task the Boss seat, watch Fast-Lane/Standard routing and tiered Carbon/Neon -> Hydrogen/Helium delegation update all three wall Kanban boards, sit at a desk in GTA 5-style FPV to take live control (choosing **Watch quietly / Narrate / Step away**) and hand back an attributed diff, enforce un-overrulable QA Verifier sign-off from a clean worktree before deterministic merge, exercise knock-budget/debt gates and blind two-person audits, and kill/restart with zero-cost away staging reconstructed from the SQLite event log.

## v1 Scope vs. Explicit v2 Non-Goals

- **In v1:** Office space only (Commons, department clusters, private rooms, CEO office, contractor hot-desk corner, ephemeral audit room), PC-first WebXR-ready React Three Fiber UI, role charters before personalities, full governance/territory/knock/audit/takeover spine, `agy` CLI harness swap.
- **Explicitly v2:** Personal Lounge (calendar, shows, web browsing, food-ordering agents), Game Room (chess/multiplayer wrapper), native Meta Quest build, bespoke character personalities/voices, multi-tenant cloud SaaS or pooling personal quotas across multiple users.

## Repository Layout

- `kanban/schema.json` — JSON Schema validating the canonical dataset.
- `kanban/project.json` — Single source of truth for **7 milestones (`M0`–`M6`)**, **6 departments**, **7 role charters**, and **34 tickets (`VO-001`–`VO-034`)**.
- `kanban/BOARD.md` — Generated Roll-Up, Ready Queue, Whole Company Board, and Department Boards.
- `kanban/tickets/VO-*.md` — 34 standalone Markdown ticket files with YAML frontmatter (ready to feed to Kairon/Antigravity as `KAIRON_INPUT_DOCUMENT` or issue bodies).
- `kanban/exports/kanban_tickets.csv` — CSV export importable into Linear, Jira, Notion, or Google Sheets.
- `kanban/exports/github_seed.json` — Labels, milestones, and ordered issues payload for GitHub bootstrapping.
- `scripts/generate_views.py` — Deterministically regenerates `BOARD.md`, `tickets/*.md`, CSV, and `github_seed.json`.
- `scripts/validate_kanban.py` — Validates schema, DAG acyclicity, edge symmetry, `Ready` status invariant, Kairon paths, generated views, and Vision doc traceability.
- `scripts/export_github_project.sh` — Seeds labels, milestones, and all 34 issues into a GitHub repo (`--dry-run` by default-safe preview).

## Quick Commands

```bash
# Regenerate all derived views from kanban/project.json
python3 scripts/generate_views.py

# Run full integrity, DAG, Kairon path, and Vision traceability validation
python3 scripts/validate_kanban.py

# Preview GitHub seeding with zero network writes
bash scripts/export_github_project.sh --dry-run

# Seed a GitHub repository once you create/choose one
bash scripts/export_github_project.sh --repo <owner/repo>
```
