---
id: "VO-024"
title: "Workstation Staged-Surface Publisher & Preview Proxy"
milestone: "M4"
department: "Daemon & Takeover API"
status: "Backlog"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-023"]
blocks: ["VO-025", "VO-029"]
---

# VO-024: Workstation Staged-Surface Publisher & Preview Proxy

**Milestone:** `M4` — Local Office Daemon & FPV Takeover API  
**Department:** Daemon & Takeover API  
**Owner Role:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Let each agent seat stage its focal screen artifact (diff hunk + line anchor, failing test log, spec markdown, image/render, or sandboxed dev-server preview URL + question banner) so sitting down in FPV opens directly to what needs Jeff's eyes—and remembers where it was left.

## Technical Spec

Create `internal/server/workstation.go` backed by `desk_screens` in SQLite. Provide `stage_screen` tool/API accepting `{seat_id, surface_type: diff|file|log|spec|image|preview_url, path_or_url, anchor_line, focal_question, cursor_state}`. Serve worktree files safely through `PathAuthorizer` (read-only in view mode) and proxy localhost preview ports with strict sandboxed iframe headers (`CSP` frame-ancestors localhost only). Persist scroll/tab/anchor state across stand-up and sit-down.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 20 (Walk to desk and see work on virtual screen)
- Dec 21 #5 (GTA-style FPV workstation loading straight into curated work)

## Dependencies

- **Depends on:** `VO-023`
- **Blocks:** `VO-025`, `VO-029`

## Acceptance Criteria

- [ ] `GET /api/seats/:id/screen` returns the staged artifact payload, diff hunk context, anchor line, and agent question banner.
- [ ] Attempted path traversal on staged file reads is blocked by `PathAuthorizer`.
- [ ] Last-viewed screen state survives stand-up, reconnect, and daemon restart.
- [ ] Preview proxy refuses non-loopback upstream targets (SSRF guard).

## QA Handoff Verification

Run `go test -race ./internal/server/... -run TestWorkstation` covering diff anchoring, persistence across restart, path traversal denial, and SSRF protection.
