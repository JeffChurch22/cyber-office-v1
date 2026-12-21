---
id: "VO-008"
title: "Three-Way Territory Guard (Personal / Project / Handoff Tray)"
milestone: "M1"
department: "Governance & State"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "extend"
kairon_paths: ["internal/guard/scope.go"]
depends_on: ["VO-005", "VO-007"]
blocks: ["VO-009", "VO-010", "VO-011", "VO-012"]
---

# VO-008: Three-Way Territory Guard (Personal / Project / Handoff Tray)

**Milestone:** `M1` — Office State Spine & Three-Way Territory  
**Department:** Governance & State  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `extend`

## Summary

Enforce deterministic filesystem territory boundaries in Go so permanent staff permanently own their personal desk notes, nobody (including Boss) can modify another agent's desk, project writes stay inside role-scoped worktrees, and QA pulls only from the write-once Handoff Tray.

## Technical Spec

Create `internal/territory/guard.go` implementing `PathAuthorizer` (consumed by both ACP `ReadTextFile`/`WriteTextFile` and pre-tool hooks). Resolve canonical real paths (`filepath.EvalSymlinks` on existing parent) before checking globs. Zones: (1) `.office/desks/<seat>/` — RW by owner, RO by Boss/CEO/Auditor, NONE by peers; (2) `.worktrees/<ticket>/` — RW scoped to seat/department globs; (3) `.office/handoff/<ticket>/` — create/append manifest by submitting Lead/Contractor, RO by QA Verifier, never editable after submission.

## Kairon Reference Paths

- `internal/guard/scope.go`

## Vision Doc Traceability

- Dec 21 #1 (File ownership: permanent staff vs. contractors)
- Dec 21 #1 (Three-way split: personal / project / handoff tray)

## Dependencies

- **Depends on:** `VO-005`, `VO-007`
- **Blocks:** `VO-009`, `VO-010`, `VO-011`, `VO-012`

## Acceptance Criteria

- [ ] Boss writing to `.office/desks/backend-lead/notes.md` returns a typed `ErrTerritoryDenied` error while reading succeeds.
- [ ] Symlink escape pointing from inside a worktree to `/etc/passwd` or a peer's desk is resolved and blocked.
- [ ] QA attempting to read directly from a developer's personal desk or write into production `src/` is blocked.
- [ ] Modifying an already-submitted `.office/handoff/<ticket>/handoff.yaml` fails immutability check.

## QA Handoff Verification

Run `go test -race ./internal/territory/...` covering symlink traversal, cross-desk writes, Boss read-only desk check, and Handoff Tray immutability.
