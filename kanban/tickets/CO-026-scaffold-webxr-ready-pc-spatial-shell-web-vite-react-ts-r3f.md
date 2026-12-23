---
id: "CO-026"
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
depends_on: ["CO-001", "CO-023"]
blocks: ["CO-027"]
---

# CO-026: Scaffold WebXR-Ready PC Spatial Shell (web/ — Vite + React + TS + R3F)

**Milestone:** `M5` — PC-First Spatial Shell & GTA-Style FPV Workstations  
**Department:** Spatial Shell & FPV UI  
**Owner Role:** Frontend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `net_new`

## Summary

Initialize the browser-based 3D frontend (`web/`) using Vite, React, TypeScript, Tailwind CSS, React Three Fiber, and `@react-three/xr` hooks so v1 runs smoothly on PC desktop today while preserving a direct WebXR upgrade path to Meta Quest in v2. Includes a 3D <-> 2D low-power renderer toggle adapting `iamlukethedev/Hermes3D`'s MIT-licensed Phaser 3 `pixel-office` mode on the same live WebSocket office state stream.

## Technical Spec

Create `web/` with `vite`, `react`, `typescript`, `@react-three/fiber`, `@react-three/drei`, `@react-three/xr`, and `zustand`. Build `src/store/officeStore.ts` syncing initial snapshot + incremental WebSocket events (`since_seq` reconnect). Implement `src/world/CameraRig.tsx` supporting toggleable **First-Person** (WASD + pointer-lock mouse look) and **Third-Person** (orbit/click-to-walk avatar) modes using a shared world-meter coordinate system ready for WebXR `<XR>` origin mounting. Port/adapt `iamlukethedev/Hermes3D`'s MIT-licensed Phaser 3 `src/features/pixel-office/` behind a clean `3D <-> 2D` low-power renderer toggle (zero-fan laptop/handheld view) driven by the same `officeStore` WebSocket stream. Reuse its WS-to-3D activity cue and optional voice-hook patterns (`src/lib/office`, `src/lib/voice`). Keep `kairon office serve` as the sole backend (no Next.js server or `~/.hermes` persistence) and record MIT attribution in `web/THIRD_PARTY_NOTICES.md`.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Presence: first-person & third-person PC fallback
- Dec 20 (PC screen first, reusable for Quest VR later)
- Dec 23 (Hybrid Hermes3D MIT pixel-office 2D toggle & WS/voice patterns)

## Dependencies

- **Depends on:** `CO-001`, `CO-023`
- **Blocks:** `CO-027`

## Acceptance Criteria

- [ ] `npm run build` and `tsc --noEmit` succeed cleanly inside `web/`.
- [ ] Store reconnects automatically after simulated daemon restart using `since_seq` without losing board state.
- [ ] Player can toggle smoothly between First-Person WASD and Third-Person click-to-walk cameras with `V` key.
- [ ] Scene graph wraps root canvas cleanly for future WebXR session entry with zero VR-only blocking requirements on PC.
- [ ] `3D <-> 2D` toggle switches cleanly between R3F 3D and Phaser pixel-office renderers on the same live WebSocket office state stream, with MIT attribution recorded in `web/THIRD_PARTY_NOTICES.md`.

## QA Handoff Verification

Run `npm ci && npx tsc --noEmit && npm run build` in `web/` plus Playwright smoke check loading the 3D scene with zero console errors.
