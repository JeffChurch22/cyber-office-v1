---
id: "VO-030"
title: "Live Takeover HUD & Zero-Friction 'Watch / Narrate / Step Away' Switcher"
milestone: "M5"
department: "Spatial Shell & FPV UI"
status: "Backlog"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Frontend Lead"
agy_model: "gemini-4-neon-medium"
estimate_pts: 5
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-025", "VO-029"]
blocks: ["VO-032"]
---

# VO-030: Live Takeover HUD & Zero-Friction 'Watch / Narrate / Step Away' Switcher

**Milestone:** `M5` — PC-First Spatial Shell & GTA-Style FPV Workstations  
**Department:** Spatial Shell & FPV UI  
**Owner Role:** Frontend Lead | **Model:** `gemini-4-neon-medium` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Wire the explicit `Let Me Drive` control takeover inside FPV workstation mode with an instant click-or-voice behavior prompt (`Watch quietly`, `Narrate`, `Step away`), remembered per-agent defaults, mid-session switching without standing up, and a clean `Hand Back` diff review confirmation.

## Technical Spec

Create `web/src/fpv/TakeoverHUD.tsx` connected to `VO-025` endpoints. Pressing `F` or clicking `Let Me Drive` opens an inline zero-friction bar pre-highlighting the agent's last chosen mode (also wired to optional Web Speech keyword commands for voice selection). Enables write mode inside Monaco once `/takeover` confirms turn pause. In `narrate` mode, display a non-blocking side chip showing agent cursor/line notes. Clicking `Hand Back` shows the captured CEO diff summary before resuming the agent.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 21 #6 (Explicit view -> control handoff; diff feedback)
- Dec 21 #7 (Decided in the moment: watch quietly / narrate / step away; click or voice; switchable mid-session)

## Dependencies

- **Depends on:** `VO-025`, `VO-029`
- **Blocks:** `VO-032`

## Acceptance Criteria

- [ ] Monaco remains strictly read-only in `view` mode and unlocks only after `/takeover` confirms `ceo_driving`.
- [ ] Mode selector remembers the last choice per seat and supports switching mid-session without exiting FPV.
- [ ] Optional voice trigger recognizes `watch`, `narrate`/`talk`, and `step away` cleanly with click fallback.
- [ ] `Hand Back` displays the attributed diff sent to the agent and returns the workstation to `view` mode.

## QA Handoff Verification

Run Playwright test performing `view -> Let Me Drive (narrate) -> edit buffer -> switch to watch_quietly -> Hand Back` verifying daemon receives attributed diff.
