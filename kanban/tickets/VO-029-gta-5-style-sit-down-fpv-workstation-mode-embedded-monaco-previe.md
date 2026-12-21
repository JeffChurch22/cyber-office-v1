---
id: "VO-029"
title: "GTA 5-Style Sit-Down FPV Workstation Mode & Embedded Monaco/Preview"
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
depends_on: ["VO-024", "VO-027"]
blocks: ["VO-030", "VO-031"]
---

# VO-029: GTA 5-Style Sit-Down FPV Workstation Mode & Embedded Monaco/Preview

**Milestone:** `M5` — PC-First Spatial Shell & GTA-Style FPV Workstations  
**Department:** Spatial Shell & FPV UI  
**Owner Role:** Frontend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 8 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `net_new`

## Summary

Implement the signature GTA 5-style workstation transition: approaching any desk prompts `Press E to View Work`, smoothly tweens the camera into the seated screen (using the animation as the loading mask with zero spinners), and loads straight into the agent's staged diff, test log, spec, image, or live app preview.

## Technical Spec

Create `web/src/fpv/WorkstationFPV.tsx` + `src/fpv/ProximityPrompt.tsx`. Trigger `GET /api/seats/:id/screen` at start of the ~450ms sit-down camera tween so content is ready as the screen fills the viewport. Render surface adapters: Monaco Diff/Code Editor (bundled locally, auto-scrolled to `anchor_line`), live NDJSON `step_update` terminal pane, Markdown spec renderer, image/render viewer, and sandboxed preview iframe (`sandbox="allow-scripts allow-same-origin"`). Pressing `Esc` stands up and saves scroll/tab state back to `/api/seats/:id/screen`.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 20 (Walk to desk, view work on virtual screen)
- Dec 21 #5 (GTA-style sit-down FPV computer-use mode; no spinner)

## Dependencies

- **Depends on:** `VO-024`, `VO-027`
- **Blocks:** `VO-030`, `VO-031`

## Acceptance Criteria

- [ ] Walking within interaction radius shows `Press E to View Work` with seat role and focal question preview.
- [ ] Sit-down tween fills viewport smoothly with zero loading spinner flash when screen data resolves within tween duration.
- [ ] Staged diff opens automatically scrolled to the exact `anchor_line` flagged by the agent.
- [ ] Standing up (`Esc`) restores camera position and preserves the screen's scroll/tab state on next sit-down.

## QA Handoff Verification

Run Playwright E2E test triggering `E` at a seeded desk, verifying Monaco diff mounts at target hunk line, and checking `Esc` returns cleanly to 3D navigation.
