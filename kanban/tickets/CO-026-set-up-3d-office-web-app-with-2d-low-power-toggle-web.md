---
id: "CO-026"
title: "Set Up 3D Office Web App with 2D Low-Power Toggle (web/)"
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

# CO-026: Set Up 3D Office Web App with 2D Low-Power Toggle (web/)

**Owner:** Frontend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-001`, `CO-023` | **Unblocks:** `CO-027`

## What we're building

Scaffold the PC browser frontend in `web/` using Vite, React, TypeScript, Tailwind CSS, React Three Fiber, and WebXR hooks (ready for Meta Quest later). Add a `3D <-> 2D` low-power toggle by adapting `iamlukethedev/Hermes3D`'s MIT Phaser 3 `pixel-office` mode on the same live WebSocket stream.

## How it works

Create `web/` with `vite`, `react`, `typescript`, `@react-three/fiber`, `@react-three/drei`, `@react-three/xr`, and `zustand`. Build `src/store/officeStore.ts` to load the initial snapshot and apply WebSocket updates (reconnecting with `since_seq`). Build `src/world/CameraRig.tsx` supporting **First-Person** (WASD + pointer-lock mouse look) and **Third-Person** (orbit/click-to-walk) modes in real-world meters ready for `<XR>`. Port `iamlukethedev/Hermes3D`'s MIT `src/features/pixel-office/` (Phaser 3) behind a `3D <-> 2D` toggle for low-fan laptops and handhelds, plus reuse its WS-to-3D cue and optional voice-hook patterns (`src/lib/office`, `src/lib/voice`). Keep `kairon office serve` as the only backend (no Next.js server or `~/.hermes` state) and record MIT attribution in `web/THIRD_PARTY_NOTICES.md`.

## Done when

- [ ] `npm run build` and `tsc --noEmit` pass inside `web/`.
- [ ] Store reconnects after a daemon restart using `since_seq` with no lost board state.
- [ ] `V` toggles smoothly between First-Person WASD and Third-Person click-to-walk.
- [ ] Root canvas supports future WebXR entry without blocking PC users.
- [ ] `3D <-> 2D` toggle switches cleanly between R3F 3D and Phaser pixel-office views on the same live WebSocket stream, with MIT attribution in `web/THIRD_PARTY_NOTICES.md`.

## How to test

Run `npm ci && npx tsc --noEmit && npm run build` in `web/`, plus a Playwright smoke test confirming the 3D scene loads with zero console errors.

<details>
<summary>Vision notes</summary>

- Presence: first-person & third-person PC fallback
- Dec 20 (PC screen first, reusable for Quest VR later)
- Dec 23 (Hybrid Hermes3D MIT pixel-office 2D toggle & WS/voice patterns)
</details>
