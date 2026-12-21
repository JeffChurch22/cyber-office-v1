---
id: "CO-028"
title: "In-World Diegetic Wall Kanban Boards (Roll-Up, Company & Department)"
milestone: "M5"
department: "Spatial Shell & FPV UI"
status: "Backlog"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Frontend Lead"
agy_model: "gemini-4-hydrogen-high"
estimate_pts: 5
kairon_action: "net_new"
kairon_paths: []
depends_on: ["CO-018", "CO-027"]
blocks: ["CO-031"]
---

# CO-028: In-World Diegetic Wall Kanban Boards (Roll-Up, Company & Department)

**Milestone:** `M5` — PC-First Spatial Shell & GTA-Style FPV Workstations  
**Department:** Spatial Shell & FPV UI  
**Owner Role:** Frontend Lead | **Model:** `gemini-4-hydrogen-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Mount physical, readable wall Kanban boards inside the 3D office: the Summary Roll-Up and Whole Company Board in the Commons visible from the CEO doorway, plus scoped Department Boards at each cluster—displaying owner badges, aging heat, live quota burn/runway vs. reset ETA, per-department budget slices, and human-alert flags.

## Technical Spec

Create `web/src/world/WallBoards.tsx` using crisp canvas/drei-HTML diegetic textures mapped onto wall meshes so boards stay readable at walking distance without opening a menu. Cards render owner seat badge, title, Fast-Lane tag, aging tint (`normal` / `aging` / `stale_alert`), and `CEO_OVERRIDE` / `QA_FAIL` indicators. Add a compact quota burn-rate strip on the Commons Roll-Up board showing remaining 5-hour and weekly `%` with reset countdowns, predicted runway ETA (`empty in X` vs. `resets in Y`, highlighted red when `runway < reset`), per-department allocated-vs-burned slice bars (highlighting `70%` down-tier, `90%` drain, and `100%` parked states), and the current top-burning agent/ticket. Clicking any board focuses a high-res interactive overlay showing live card details, event history, and Handoff Tray evidence.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 21 #11 (Two commons boards — summary roll-up + big company board — plus department boards)

## Dependencies

- **Depends on:** `CO-018`, `CO-027`
- **Blocks:** `CO-031`

## Acceptance Criteria

- [ ] Commons renders both Summary Roll-Up and Whole Company Board readable from the CEO doorway position.
- [ ] Commons Summary Roll-Up includes a live quota burn strip showing 5h/weekly `%`, reset countdowns, runway ETA (flagging red when runway < reset), per-department slice bars, and the top burner.
- [ ] Each department cluster displays only its own department's filtered board slice.
- [ ] Moving or failing a ticket on the daemon updates all affected wall boards live within <1s.
- [ ] Clicking a card opens detail drawer showing Handoff Tray SHA, QA verdict, and event log.

## QA Handoff Verification

Run Playwright test verifying a live daemon status mutation updates Roll-Up, Company, and Department board DOM/texture counts identically, and confirming the burn strip flags red when simulated runway < reset countdown.
