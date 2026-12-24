---
id: "CO-028"
title: "Mount Readable Kanban Boards on the 3D Office Walls"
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

# CO-028: Mount Readable Kanban Boards on the 3D Office Walls

**Owner:** Frontend Lead | **Model:** `gemini-4-hydrogen-high` | **Size:** 5 pts  
**Depends on:** `CO-018`, `CO-027` | **Unblocks:** `CO-031`

## What we're building

Put physical, readable Kanban boards right on the 3D walls: the Roll-Up and Whole Company boards in the Commons, plus one scoped board per department. Show card owners, aging heat, live quota burn/runway, and alert flags.

## How it works

Create `web/src/world/WallBoards.tsx` using crisp canvas or `drei` HTML textures mapped onto wall meshes so boards read cleanly while walking. Each card shows owner badge, title, Fast-Lane tag, aging tint (`normal` / `aging` / `stale_alert`), and `CEO_OVERRIDE` / `QA_FAIL` flags. On the Commons Roll-Up board, add a compact quota strip: 5-hour and weekly `%` left, reset countdowns, runway ETA (`empty in X` vs. `resets in Y`, red when `runway < reset`), per-department slice bars (`70%` down-tier, `90%` drain, `100%` parked), and top-burning agent/ticket. Clicking a board opens a full interactive overlay with card details, event history, and Handoff Tray evidence.

## Done when

- [ ] Commons shows both Summary Roll-Up and Whole Company boards readable from the CEO doorway.
- [ ] Summary Roll-Up shows the live quota strip (5h/weekly `%`, reset timers, runway ETA flagged red when short, department slice bars, and top burner).
- [ ] Each department cluster shows only its own department's cards.
- [ ] Daemon status changes update all matching wall boards in under 1 second.
- [ ] Clicking a card opens a detail drawer with Handoff Tray SHA, QA verdict, and event log.

## How to test

Run Playwright test changing a ticket on the daemon and checking that Roll-Up, Company, and Department boards match—and that the burn strip turns red when runway < reset.

<details>
<summary>Vision notes</summary>

- Dec 21 #11 (Two commons boards — summary roll-up + big company board — plus department boards)
</details>
