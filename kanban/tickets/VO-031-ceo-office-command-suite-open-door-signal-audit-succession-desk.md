---
id: "VO-031"
title: "CEO Office Command Suite, Open-Door Signal & Audit/Succession Desk"
milestone: "M5"
department: "Spatial Shell & FPV UI"
status: "Backlog"
priority: "P1"
fast_lane_class: "Standard"
owner_role: "Frontend Lead"
agy_model: "gemini-4-hydrogen-high"
estimate_pts: 5
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-017", "VO-022", "VO-028", "VO-029"]
blocks: ["VO-032"]
---

# VO-031: CEO Office Command Suite, Open-Door Signal & Audit/Succession Desk

**Milestone:** `M5` — PC-First Spatial Shell & GTA-Style FPV Workstations  
**Department:** Spatial Shell & FPV UI  
**Owner Role:** Frontend Lead | **Model:** `gemini-4-hydrogen-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Build Jeff's CEO Office desk console and literal interactive door: toggle Open/Closed door to control walk-up knocks, triage the one-line Knock Queue (including post-deeming invalid emergencies), trigger on-demand exception standups, and decide on two-person audit reports + seat succession.

## Technical Spec

Create `web/src/ceo/CEOConsole.tsx` mounted on Jeff's CEO workstation FPV screen plus the physical clickable door mesh (`DoorToggle.tsx`). Panels: (1) **Knock Queue** showing category badge, remaining agent knock budget/debt, and `Wave In` / `Bounce to Boss` / `Mark Emergency Invalid (2x debt)` buttons; (2) **Standup Briefing** triggering `POST /api/standup`; (3) **Audit Firm Reports** displaying Blind Fresh-Eyes vs Returning Auditor convergence, surviving **Dissent**, shadow-trial cost-per-passed-ticket comparison table, and `Keep` / `Coach` / `Replace` actions launching **Succession Modal** (`Inherit` / `Archive` / `Selective` drawer picker).

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 21 #2 (Succession UI)
- Dec 21 #3 & #4 (Outside audit report & dissent display)
- Dec 21 #8 (CEO open/closed door signal)
- Dec 21 #9 (Knock queue actions)
- Dec 21 #12 (On-demand standup)

## Dependencies

- **Depends on:** `VO-017`, `VO-022`, `VO-028`, `VO-029`
- **Blocks:** `VO-032`

## Acceptance Criteria

- [ ] Toggling the physical CEO door updates `/api/ceo/door` and visibly changes doorway signage + lighting.
- [ ] `Mark Emergency Invalid` triggers 2x debt update immediately visible on that agent's knock meter.
- [ ] Audit report renders unresolved dissent explicitly side-by-side (never hidden inside one summary).
- [ ] Succession modal lets Jeff pick `Inherit`, `Archive`, or specific `Selective` drawers before executing replacement.

## QA Handoff Verification

Run Playwright test toggling door, triaging a seeded knock, inspecting a two-person audit report with dissent, and executing a selective succession against a test seat.
