---
id: "VO-026"
title: "Scaffold WebXR-Ready PC Spatial Shell (web/ — Vite + React + TS + R3F)"
milestone: "M5"
department: "Spatial Shell & FPV UI"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Frontend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-001", "VO-023"]
blocks: ["VO-027"]
---

# VO-026: Scaffold WebXR-Ready PC Spatial Shell (web/ — Vite + React + TS + R3F)

**Milestone:** `M5` — PC-First Spatial Shell & GTA-Style FPV Workstations  
**Department:** Spatial Shell & FPV UI  
**Owner Role:** Frontend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `net_new`

## Summary

Initialize the browser-based 3D frontend (`web/`) using Vite, React, TypeScript, Tailwind CSS, React Three Fiber, and `@react-three/xr` hooks so v1 runs smoothly on PC desktop today while preserving a direct WebXR upgrade path to Meta Quest in v2.

## Technical Spec

Create `web/` with `vite`, `react`, `typescript`, `@react-three/fiber`, `@react-three/drei`, `@react-three/xr`, and `zustand`. Build `src/store/officeStore.ts` syncing initial snapshot + incremental WebSocket events (`since_seq` reconnect). Implement `src/world/CameraRig.tsx` supporting toggleable **First-Person** (WASD + pointer-lock mouse look) and **Third-Person** (orbit/click-to-walk avatar) modes using a shared world-meter coordinate system ready for WebXR `<XR>` origin mounting.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Presence: first-person & third-person PC fallback
- Dec 20 (PC screen first, reusable for Quest VR later)

## Dependencies

- **Depends on:** `VO-001`, `VO-023`
- **Blocks:** `VO-027`

## Acceptance Criteria

- [ ] `npm run build` and `tsc --noEmit` succeed cleanly inside `web/`.
- [ ] Store reconnects automatically after simulated daemon restart using `since_seq` without losing board state.
- [ ] Player can toggle smoothly between First-Person WASD and Third-Person click-to-walk cameras with `V` key.
- [ ] Scene graph wraps root canvas cleanly for future WebXR session entry with zero VR-only blocking requirements on PC.

## QA Handoff Verification

Run `npm ci && npx tsc --noEmit && npm run build` in `web/` plus Playwright smoke check loading the 3D scene with zero console errors.
