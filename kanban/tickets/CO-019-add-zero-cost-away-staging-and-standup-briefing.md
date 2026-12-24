---
id: "CO-019"
title: "Add Zero-Cost Away Staging and Standup Briefing"
milestone: "M3"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P1"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "net_new"
kairon_paths: []
depends_on: ["CO-007", "CO-018"]
blocks: ["CO-023"]
---

# CO-019: Add Zero-Cost Away Staging and Standup Briefing

**Owner:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-007`, `CO-018` | **Unblocks:** `CO-023`

## What we're building

Spend zero tokens pretending agents are busy while you are away. When you open the office or ask for a standup, read SQLite events since your last visit to place avatars and list only what changed or needs you.

## How it works

Create `internal/office/staging.go`. `BuildSceneSnapshot(now)` reads `events`, `seats`, `board_cards`, and `knocks` with zero LLM calls and outputs desk poses (`working`, `idle`, `blocked`, `at_whiteboard`, `knocking`, `absent_contractor`), sticky notes, and active contractor desks. `GenerateStandup(since)` builds four exception lists straight from SQLite: Blocked, Aging, Decisions Needed, and Shipped Since Last Visit. Only call `gemini-helium-low` for a short prose summary if you explicitly ask.

## Done when

- [ ] `BuildSceneSnapshot` makes zero LLM calls and reproduces the same office layout from any event log.
- [ ] Closed contractor tickets vanish from the hot-desk corner on entry.
- [ ] Standup briefing skips unchanged routine cards and shows only exceptions and newly shipped work.
- [ ] Updating `last_presence_at` moves the cursor cleanly for the next visit.

## How to test

Run `go test -race ./internal/office/... -run 'TestStaging|TestStandup'` with a nil inference backend. Confirm zero LLM calls during staging.

<details>
<summary>Vision notes</summary>

- Presence: first-person, third-person, and while Jeff is away (staging trick)
- Dec 21 #12 (Async by default; standup scene on entry / on demand)
</details>
