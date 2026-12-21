# Cyber Office Spatial OS v1 — Kanban Project

A self-contained, single-source-of-truth Kanban project breaking down **Cyber Office Spatial OS v1** (from `CYBER-OFFICE-SPATIAL-OS-VISION.md`, Dec 19–21, 2026) on top of **`jbrinkman/kairon`** (formerly `jbrinkman/kiro-krew`, MIT License), running on existing Antigravity plan quota via unmodified `agy` CLI (`agy -p`, `stream-json`, and `agy acp`).

## v1 Definition of Done

A solo CEO (Jeff) can run `kairon office up`, open the PC-first WebXR-ready 3D office shell, task the Boss seat, watch Fast-Lane/Standard routing and tiered Carbon/Neon -> Hydrogen/Helium delegation update all three wall Kanban boards, sit at a desk in GTA 5-style FPV to take live control (choosing **Watch quietly / Narrate / Step away**) and hand back an attributed diff, enforce un-overrulable QA Verifier sign-off from a clean worktree before deterministic merge, exercise knock-budget/debt gates and blind two-person audits, and kill/restart with zero-cost away staging reconstructed from the SQLite event log.

## v1 Scope vs. Explicit v2 Non-Goals

- **In v1:** Office space only (Commons, department clusters, private rooms, CEO office, contractor hot-desk corner, ephemeral audit room), PC-first WebXR-ready React Three Fiber UI, role charters before personalities, full governance/territory/knock/audit/takeover spine, `agy` CLI harness swap.
- **Explicitly v2:** Personal Lounge (calendar, shows, web browsing, food-ordering agents), Game Room (chess/multiplayer wrapper), native Meta Quest build, bespoke character personalities/voices, multi-tenant cloud SaaS or pooling personal quotas across multiple users.

## Prerequisites (Linux / WSL2)

- **Go 1.26.5+** (see `go.mod`; `GOTOOLCHAIN=auto` can fetch it automatically if network access is enabled)
- **GitHub CLI (`gh`)** — authenticated against `github.com`
- **Antigravity CLI (`agy`)** — installed and signed in locally for live inference (`M0` tickets `CO-002`–`CO-006`)
- **Node.js 22+** — used for the future `web/` spatial shell (`M5`) and Kairon tooling

## Upstream Attribution

The Go orchestration baseline (`cmd/kairon/`, `internal/*`, `.kairon/`, `.kiro/`, `Taskfile.yml`) is imported from **[`jbrinkman/kairon`](https://github.com/jbrinkman/kairon)** (formerly `jbrinkman/kiro-krew`, commit `ec7bf83`) under the **MIT License** (see [`LICENSE`](LICENSE) and [`docs/UPSTREAM-KAIRON-README.md`](docs/UPSTREAM-KAIRON-README.md)).

## Repository Layout

### Code & Runtime Boundaries
- `cmd/kairon/`, `internal/*` — Imported `jbrinkman/kairon` Go baseline (swapped from `kiro-cli` to `agy` across `M0`).
- `.kairon/`, `.kiro/` — Upstream Kairon specs, scripts, and eval templates kept intact for guard/eval tooling.
- `charters/` — Tracked machine-enforced role charters (`M2`, `CO-012`+).
- `web/` — WebXR-ready React Three Fiber PC spatial shell (`M5`, `CO-026`+).
- `.office/` — Gitignored local runtime state (`office.db`, `desks/`, `handoff/`, `archives/`, `runtime/`, `logs/`).
- `Taskfile.yml`, `go.mod`, `go.sum` — Build and test configuration.

### Kanban & Planning Source of Truth
- `kanban/schema.json` — JSON Schema validating the canonical dataset.
- `kanban/project.json` — Single source of truth for **7 milestones (`M0`–`M6`)**, **6 departments**, **7 role charters**, and **34 tickets (`CO-001`–`CO-034`)**.
- `kanban/BOARD.md` — Generated Roll-Up, Ready Queue, Whole Company Board, and Department Boards.
- `kanban/tickets/CO-*.md` — 34 standalone Markdown ticket files with YAML frontmatter (ready to feed to Kairon/Antigravity as `KAIRON_INPUT_DOCUMENT` or issue bodies).
- `kanban/exports/kanban_tickets.csv` — CSV export importable into Linear, Jira, Notion, or Google Sheets.
- `kanban/exports/github_seed.json` — Labels, milestones, and ordered issues payload for GitHub bootstrapping.
- `scripts/generate_views.py` — Deterministically regenerates `BOARD.md`, `tickets/*.md`, CSV, and `github_seed.json`.
- `scripts/validate_kanban.py` — Validates schema, DAG acyclicity, edge symmetry, `Ready` status invariant, Kairon paths, generated views, and Vision doc traceability.
- `scripts/export_github_project.sh` — Seeds or updates (`--update`) labels, milestones, and all 34 issues in a GitHub repo (`--dry-run` for zero-write preview).

## Quick Commands

```bash
# Run Go baseline tests and build (requires Go 1.26.5+)
go test ./...
go build -o /tmp/kairon-bin ./cmd/kairon && /tmp/kairon-bin --version

# Regenerate all derived Kanban views from kanban/project.json
python3 scripts/generate_views.py

# Run full integrity, DAG, Kairon path, and Vision traceability validation
python3 scripts/validate_kanban.py

# Preview GitHub seeding with zero network writes
bash scripts/export_github_project.sh --dry-run

# Seed or update the GitHub repository issues in place
bash scripts/export_github_project.sh --repo JeffChurch22/cyber-office-v1 --update
```
