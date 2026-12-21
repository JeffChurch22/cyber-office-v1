---
id: "VO-027"
title: "Build Office Spatial Layout: Commons, Clusters, Private Rooms & CEO Office"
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
depends_on: ["VO-026"]
blocks: ["VO-028", "VO-029"]
---

# VO-027: Build Office Spatial Layout: Commons, Clusters, Private Rooms & CEO Office

**Milestone:** `M5` — PC-First Spatial Shell & GTA-Style FPV Workstations  
**Department:** Spatial Shell & FPV UI  
**Owner Role:** Frontend Lead | **Model:** `gemini-4-neon-medium` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Build a clean, legible, stylized low-poly 3D office layout containing the Commons, department desk clusters with at-a-glance status cues, 1:1 private rooms, Jeff's CEO Office, a dynamic Contractor hot-desk corner, and an Audit Firm room that materializes only during active audits.

## Technical Spec

Create `web/src/world/OfficeScene.tsx` with data-driven room/desk layout config (`src/config/layout.json`, keeping Jeff's layout decoupled from the engine per Vision 'personal now, product-shaped later'). Render stylized geometric desks, monitors, chairs, signage, and status beacons (`working` pulse, `idle`, `blocked` warning, `knocking` chime badge, `absent` empty chair) driven by `staging` snapshot. Contractor hot-desk and Audit Firm room fade/materialize solely when active engagements/audits exist. Keep draw calls low for smooth 60 FPS on PC laptops and future Quest hardware.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Three spaces #1 (Office — Commons, desks/cubicles, private rooms)
- Dec 21 #4 (Ephemeral outside audit firm room)
- Dec 21 #8 (CEO office)
- Dec 21 #20 (Contractor hot-desk corner)

## Dependencies

- **Depends on:** `VO-026`
- **Blocks:** `VO-028`, `VO-029`

## Acceptance Criteria

- [ ] Commons, Frontend cluster, Backend cluster, QA desk, Architect desk, 2 private rooms, CEO Office, Contractor corner, and Audit room render cleanly with collision bounds.
- [ ] Desk status beacons update live from WebSocket seat events without page reload.
- [ ] Audit room and Contractor hot desks stay unlit/empty when inactive and materialize when active in staged state.
- [ ] Layout coordinates and seat assignments load from JSON config rather than hardcoded component constants.

## QA Handoff Verification

Run `npm run build` in `web/` and capture Playwright desktop screenshots from Commons doorway, department cluster, and CEO office verifying zero WebGL/console errors.
