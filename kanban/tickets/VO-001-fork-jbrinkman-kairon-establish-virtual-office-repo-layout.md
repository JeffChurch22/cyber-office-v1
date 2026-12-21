---
id: "VO-001"
title: "Fork jbrinkman/kairon & Establish Virtual Office Repo Layout"
milestone: "M0"
department: "Platform & Harness"
status: "Ready"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 2
kairon_action: "reuse"
kairon_paths: ["cmd/kairon", "internal/boundary", "internal/checks", "internal/config", "internal/eval", "internal/failure", "internal/github", "internal/guard", "internal/incidents", "internal/inference", "internal/kaironbin", "internal/logging", "internal/plan", "internal/planner", "internal/provenance", "internal/session", "internal/stageoutput", "internal/templates", "internal/tui", "internal/version", "internal/watcher", "Taskfile.yml"]
depends_on: []
blocks: ["VO-002", "VO-004", "VO-007", "VO-026"]
---

# VO-001: Fork jbrinkman/kairon & Establish Virtual Office Repo Layout

**Milestone:** `M0` — Fork Foundation & agy Harness Swap  
**Department:** Platform & Harness  
**Owner Role:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 2 pts  
**Status:** `Ready` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `reuse`

## Summary

Import the MIT-licensed jbrinkman/kairon baseline into the Virtual Office repository and establish clean directory boundaries for runtime office state (`.office/`), charters, and the future PC web shell (`web/`). Confirm the unmodified Go test suite and build pass before modifying any `kiro-cli` seams.

## Technical Spec

Preserve upstream MIT LICENSE and full Go module layout (`cmd/kairon`, `internal/*`, `Taskfile.yml`). Add `.office/` (desks, handoff tray, archives, SQLite DB, logs) and `.worktrees/` entries to `.gitignore`. Keep Kairon's existing `.kairon/` config/specs/evals layout intact so upstream guard and eval tooling continues working without structural churn. Document Go 1.26+, `gh`, and `agy` prerequisites.

## Kairon Reference Paths

- `cmd/kairon`
- `internal/boundary`
- `internal/checks`
- `internal/config`
- `internal/eval`
- `internal/failure`
- `internal/github`
- `internal/guard`
- `internal/incidents`
- `internal/inference`
- `internal/kaironbin`
- `internal/logging`
- `internal/plan`
- `internal/planner`
- `internal/provenance`
- `internal/session`
- `internal/stageoutput`
- `internal/templates`
- `internal/tui`
- `internal/version`
- `internal/watcher`
- `Taskfile.yml`

## Vision Doc Traceability

- Summary (spatial OS shell on top of real OS)
- Ground-up designed agents, Google tooling
- Scope: personal now, product-shaped later

## Dependencies

- **Depends on:** None (Ready to start)
- **Blocks:** `VO-002`, `VO-004`, `VO-007`, `VO-026`

## Acceptance Criteria

- [ ] Repository contains MIT LICENSE, upstream attribution to jbrinkman/kairon, and complete `cmd/kairon` + `internal/*` packages.
- [ ] `.gitignore` excludes `.office/runtime/`, `.office/archives/`, `.worktrees/`, and SQLite WAL/SHM files while tracking `charters/` and `.kairon/`.
- [ ] `go test ./...` passes cleanly on the unmodified baseline with zero skipped regressions.
- [ ] `go build ./cmd/kairon` produces a runnable binary reporting `--version`.

## QA Handoff Verification

Run `go test ./... && go build -o /tmp/kairon-bin ./cmd/kairon && /tmp/kairon-bin --version` inside the clean verification worktree and attach exit status 0 log.
