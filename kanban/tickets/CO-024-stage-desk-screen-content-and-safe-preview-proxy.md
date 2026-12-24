---
id: "CO-024"
title: "Stage Desk Screen Content and Safe Preview Proxy"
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
depends_on: ["CO-023"]
blocks: ["CO-025", "CO-029"]
---

# CO-024: Stage Desk Screen Content and Safe Preview Proxy

**Owner:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-023` | **Unblocks:** `CO-025`, `CO-029`

## What we're building

Let each agent pin what needs your eyes right on its desk monitor—a code diff line, failing test log, spec, image, or live preview URL plus a short question. Remember where you left off when you stand up.

## How it works

Create `internal/server/workstation.go` backed by `desk_screens` in SQLite. Expose the `stage_screen` tool/API accepting `{seat_id, surface_type: diff|file|log|spec|image|preview_url, path_or_url, anchor_line, focal_question, cursor_state}`. Serve worktree files read-only through `PathAuthorizer` in view mode. Proxy localhost preview ports only, with strict sandbox headers (`CSP` frame-ancestors localhost only) to block outside targets (SSRF guard). Save scroll, tab, and anchor state across restarts.

## Done when

- [ ] `GET /api/seats/:id/screen` returns the staged item, diff context, `anchor_line`, and agent question banner.
- [ ] `PathAuthorizer` blocks path traversal attempts on staged file reads.
- [ ] Last scroll, tab, and anchor state survive stand-up, reconnect, and daemon restart.
- [ ] Preview proxy refuses non-localhost upstream URLs (SSRF guard).

## How to test

Run `go test -race ./internal/server/... -run TestWorkstation`. Confirm diff anchoring, restart persistence, traversal block, and SSRF protection.

<details>
<summary>Vision notes</summary>

- Dec 20 (Walk to desk and see work on virtual screen)
- Dec 21 #5 (GTA-style FPV workstation loading straight into curated work)
</details>
