---
id: "CO-031"
title: "Build CEO Office Console, Door Toggle, and Audit/Succession Desk"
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
depends_on: ["CO-017", "CO-022", "CO-028", "CO-029"]
blocks: ["CO-032"]
---

# CO-031: Build CEO Office Console, Door Toggle, and Audit/Succession Desk

**Owner:** Frontend Lead | **Model:** `gemini-4-hydrogen-high` | **Size:** 5 pts  
**Depends on:** `CO-017`, `CO-022`, `CO-028`, `CO-029` | **Unblocks:** `CO-032`

## What we're building

Build your CEO Office desk console and clickable physical door. Toggle Open/Closed door to control knocks, triage the Knock Queue (including marking fake emergencies), trigger standups, and review audit reports and seat succession.

## How it works

Create `web/src/ceo/CEOConsole.tsx` (on your CEO desk FPV screen) and `DoorToggle.tsx` (clickable door mesh for the open/closed door signal). Include 3 panels: (1) **Knock Queue**: category badge, agent knock budget/debt, and `Wave In` / `Bounce to Boss` / `Mark Emergency Invalid (2x debt)` buttons; (2) **Standup Briefing**: button calling `POST /api/standup`; (3) **Audit Firm Reports**: blind Fresh-Eyes vs. Returning Auditor agreements, side-by-side **Dissent**, shadow-trial cost-per-passed-ticket table, and `Keep` / `Coach` / `Replace` buttons opening the **Succession Modal** (`Inherit` / `Archive` / `Selective` drawer picker).

## Done when

- [ ] Clicking the CEO door calls `/api/ceo/door` and updates door signage and lighting right away.
- [ ] `Mark Emergency Invalid` applies 2x debt immediately on that agent's knock meter.
- [ ] Audit reports show unresolved dissent side-by-side (never hidden in one summary).
- [ ] Succession modal lets you pick `Inherit`, `Archive`, or specific `Selective` drawers before replacing a seat.

## How to test

Run Playwright test toggling the door, handling a seeded knock, viewing an audit report with dissent, and running a selective succession on a test seat.

<details>
<summary>Vision notes</summary>

- Dec 21 #2 (Succession UI)
- Dec 21 #3 & #4 (Outside audit report & dissent display)
- Dec 21 #8 (CEO open/closed door signal)
- Dec 21 #9 (Knock queue actions)
- Dec 21 #12 (On-demand standup)
</details>
