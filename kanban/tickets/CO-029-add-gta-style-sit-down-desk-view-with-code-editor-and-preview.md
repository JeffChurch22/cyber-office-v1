---
id: "CO-029"
title: "Add GTA-Style Sit-Down Desk View with Code Editor and Preview"
milestone: "M5"
department: "Spatial Shell & FPV UI"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Frontend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 8
kairon_action: "net_new"
kairon_paths: []
depends_on: ["CO-024", "CO-027"]
blocks: ["CO-030", "CO-031"]
---

# CO-029: Add GTA-Style Sit-Down Desk View with Code Editor and Preview

**Owner:** Frontend Lead | **Model:** `gemini-4-neon-high` | **Size:** 8 pts  
**Depends on:** `CO-024`, `CO-027` | **Unblocks:** `CO-030`, `CO-031`

## What we're building

Walk up to any desk, see `Press E to View Work`, and smoothly slide into the seated monitor view (no loading spinner—the ~450ms camera glide masks the fetch). Open straight to the agent's staged diff, test log, spec, image, or live app preview.

## How it works

Create `web/src/fpv/WorkstationFPV.tsx` and `src/fpv/ProximityPrompt.tsx`. Start fetching `GET /api/seats/:id/screen` at the beginning of the ~450ms sit-down camera tween so the screen is ready as it fills the view. Support 5 views: local Monaco diff/code editor (scrolled to `anchor_line`), live NDJSON `step_update` terminal, Markdown spec viewer, image viewer, and sandboxed preview iframe (`sandbox="allow-scripts allow-same-origin"`). Pressing `Esc` stands back up and saves scroll and tab state to `/api/seats/:id/screen`.

## Done when

- [ ] Walking near a desk shows `Press E to View Work` with the seat role and focal question.
- [ ] Sit-down FPV glide fills the screen with no spinner flash when data loads during the tween.
- [ ] Staged diffs open scrolled straight to the agent's `anchor_line`.
- [ ] `Esc` returns to 3D walking and keeps scroll/tab state for the next sit-down.

## How to test

Run Playwright E2E test pressing `E` at a seeded desk, confirming Monaco opens at the target line and `Esc` returns cleanly to 3D view.

<details>
<summary>Vision notes</summary>

- Dec 20 (Walk to desk, view work on virtual screen)
- Dec 21 #5 (GTA-style sit-down FPV computer-use mode; no spinner)
</details>
