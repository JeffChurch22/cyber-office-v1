---
id: "CO-008"
title: "Enforce Three-Way File Ownership Rules"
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
depends_on: ["CO-005", "CO-007"]
blocks: ["CO-009", "CO-010", "CO-011", "CO-012"]
---

# CO-008: Enforce Three-Way File Ownership Rules

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-005`, `CO-007` | **Unblocks:** `CO-009`, `CO-010`, `CO-011`, `CO-012`

## What we're building

Lock down who can read and write each folder so agents stay in their lane. Each permanent agent owns its own desk, project edits stay in role-scoped worktrees, and QA reads only from the locked Handoff Tray.

## How it works

Create `internal/territory/guard.go` with `PathAuthorizer`, shared by ACP `ReadTextFile`/`WriteTextFile` and pre-tool hooks. Resolve real file paths (`filepath.EvalSymlinks` on the existing parent folder) before checking rules so symlinks cannot escape. Enforce three-way ownership zones: (1) `.office/desks/<seat>/`: read/write by the owner, read-only by Boss/CEO/Auditor, blocked for peers; (2) `.worktrees/<ticket>/`: read/write limited to the seat or department's allowed paths; (3) `.office/handoff/<ticket>/`: Lead or Contractor can create/submit, QA Verifier is read-only, and nobody can edit after submit.

## Existing code to build on

- `internal/guard/scope.go`

## Done when

- [ ] Boss can read `.office/desks/backend-lead/notes.md`, but writing returns `ErrTerritoryDenied`.
- [ ] A symlink inside a worktree pointing to `/etc/passwd` or another agent's desk is caught and blocked.
- [ ] QA cannot read developer desks or write into production `src/`.
- [ ] Editing a submitted `.office/handoff/<ticket>/handoff.yaml` fails the lock check.

## How to test

Run `go test -race ./internal/territory/...`. Confirm symlink blocks, cross-desk denials, Boss read-only desk access, and Handoff Tray lock checks pass.

<details>
<summary>Vision notes</summary>

- Dec 21 #1 (File ownership: permanent staff vs. contractors)
- Dec 21 #1 (Three-way split: personal / project / handoff tray)
</details>
