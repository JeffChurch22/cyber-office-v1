---
id: "CO-020"
title: "Add Private Room Ad-Hoc Meeting Runner"
milestone: "M3"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P2"
fast_lane_class: "Standard"
owner_role: "Staff (Down-Tier)"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "net_new"
kairon_paths: []
depends_on: ["CO-003", "CO-018"]
blocks: []
---

# CO-020: Add Private Room Ad-Hoc Meeting Runner

**Owner:** Staff (Down-Tier) | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-003`, `CO-018` | **Unblocks:** None

## What we're building

Let Boss, Leads, or you pull up to 4 agents into a private room for a short design chat or post-mortem. Save decisions back to the ticket or spec, and block recurring unattended meetings.

## How it works

Create `internal/office/meetings.go` using warm `stream-json` sessions (`CO-003`). `Convene(topic, participants, maxRounds, caller, recurrence)` enforces `maxParticipants <= 4`, `maxRounds <= 6`, and rejects any recurring schedule unless `jeffAttending == true`. Save the transcript, action items, and decision record in SQLite, link them to the referenced cards or specs, and send every agent back to its desk when the meeting ends.

## Done when

- [ ] Creating a recurring meeting without `jeffAttending == true` returns `ErrRecurringMeetingForbidden`.
- [ ] Meetings stop at `maxRounds` or consensus and log total token and shadow USD cost.
- [ ] Decisions write back to the linked ticket or spec event log.
- [ ] Ending the meeting immediately frees all seats back to their desks.

## How to test

Run `go test -race ./internal/office/... -run TestMeeting` with mock streaming sessions. All checks pass.

<details>
<summary>Vision notes</summary>

- Three spaces: Private rooms
- Dec 21 #12 (Ad-hoc meetings in private rooms; no recurring meetings without Jeff)
</details>
