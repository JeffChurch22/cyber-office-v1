---
id: "CO-030"
title: "Add Live Takeover Controls and Watch/Narrate/Step-Away Switcher"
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
depends_on: ["CO-025", "CO-029"]
blocks: ["CO-032"]
---

# CO-030: Add Live Takeover Controls and Watch/Narrate/Step-Away Switcher

**Owner:** Frontend Lead | **Model:** `gemini-4-neon-medium` | **Size:** 5 pts  
**Depends on:** `CO-025`, `CO-029` | **Unblocks:** `CO-032`

## What we're building

Wire `Let Me Drive` inside desk FPV mode with a quick click-or-voice mode picker (`Watch quietly`, `Narrate`, `Step away`). Remember your last choice per agent, let you switch anytime without standing up, and show your diff before handing control back.

## How it works

Create `web/src/fpv/TakeoverHUD.tsx` connected to `CO-025` routes. Pressing `F` or clicking `Let Me Drive` opens an inline bar pre-highlighting that agent's last mode (plus optional Web Speech voice commands). Unlock Monaco editing only after `/takeover` confirms `ceo_driving`. In `narrate` mode, show a small side chip with the agent's live cursor/line notes. Clicking `Hand Back` shows the CEO diff summary before resuming the agent.

## Done when

- [ ] Monaco stays read-only in `view` mode and unlocks only after `/takeover` returns `ceo_driving`.
- [ ] Mode picker remembers your last choice per seat and lets you switch mid-session without standing up.
- [ ] Optional voice input handles `watch`, `narrate`/`talk`, and `step away` with click fallback.
- [ ] `Hand Back` shows the attributed diff sent to the agent and returns to `view` mode.

## How to test

Run Playwright test going `view -> Let Me Drive (narrate) -> edit buffer -> switch to watch_quietly -> Hand Back`. Confirm the daemon gets the attributed diff.

<details>
<summary>Vision notes</summary>

- Dec 21 #6 (Explicit view -> control handoff; diff feedback)
- Dec 21 #7 (Decided in the moment: watch quietly / narrate / step away; click or voice; switchable mid-session)
</details>
