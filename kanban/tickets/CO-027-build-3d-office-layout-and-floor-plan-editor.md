---
id: "CO-027"
title: "Build 3D Office Layout and Floor-Plan Editor"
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
depends_on: ["CO-026"]
blocks: ["CO-028", "CO-029"]
---

# CO-027: Build 3D Office Layout and Floor-Plan Editor

**Owner:** Frontend Lead | **Model:** `gemini-4-neon-medium` | **Size:** 5 pts  
**Depends on:** `CO-026` | **Unblocks:** `CO-028`, `CO-029`

## What we're building

Build the stylized low-poly 3D office: Commons, department clusters, 1:1 private rooms, CEO Office, temporary Contractor hot-desk corner, and temporary Audit Firm room. Save time by adapting `iamlukethedev/Hermes3D`'s MIT R3F `retro-office` pieces and `company-builder` layout editor.

## How it works

Create `web/src/world/OfficeScene.tsx` driven by `src/config/layout.json` (keeping layout separate from engine code). Render desks, monitors, chairs, signs, and live status lights (`working` pulse, `idle`, `blocked`, `knocking`, `absent`) from the `staging` snapshot. Show the Contractor hot-desk corner and Audit Firm room only when engagements or audits are active. Keep draw calls low for smooth 60 FPS on laptops and future Quest headsets. Cherry-pick and adapt `iamlukethedev/Hermes3D`'s MIT `src/features/retro-office/` (desks, PBR rooms, avatars, pathing, activity cues) and `src/features/company-builder/` (`/office/builder` reading/writing `src/config/layout.json`). Keep MIT attribution in `web/THIRD_PARTY_NOTICES.md`; do not import Hermes3D's flat agent/task model.

## Done when

- [ ] Commons, Frontend cluster, Backend cluster, QA desk, Architect desk, 2 private rooms, CEO Office, Contractor corner, and Audit room render cleanly with collision bounds.
- [ ] Desk status lights update live from WebSocket events with no reload.
- [ ] Audit room and Contractor desks stay empty/unlit when inactive and appear when active.
- [ ] All positions and seat assignments load from `src/config/layout.json`.
- [ ] Layout builder edits and saves `src/config/layout.json` while keeping all required Cyber Office zones.

## How to test

Run `npm run build` in `web/` and capture Playwright screenshots from the Commons doorway, a cluster, and the CEO Office with zero WebGL/console errors.

<details>
<summary>Vision notes</summary>

- Three spaces #1 (Office — Commons, desks/cubicles, private rooms)
- Dec 21 #4 (Ephemeral outside audit firm room)
- Dec 21 #8 (CEO office)
- Dec 21 #20 (Contractor hot-desk corner)
- Dec 23 (Hybrid Hermes3D MIT retro-office assets & company-builder editor)
</details>
