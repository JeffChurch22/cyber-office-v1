---
id: "VO-020"
title: "Private Room Ad-Hoc Multi-Agent Meeting Coordinator"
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
depends_on: ["VO-003", "VO-018"]
blocks: []
---

# VO-020: Private Room Ad-Hoc Multi-Agent Meeting Coordinator

**Milestone:** `M3` — Multi-Board Engine, Staging & Two-Person Audit Firm  
**Department:** Charters & Audit Firm  
**Owner Role:** Staff (Down-Tier) | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P2` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Enable Boss, Leads, or Jeff to convene bounded, ad-hoc multi-agent design debates or post-mortems inside a private room, writing concrete decisions back to tickets/specs and forbidding unattended recurring schedules.

## Technical Spec

Create `internal/office/meetings.go` using warm `stream-json` sessions (`VO-003`). `Convene(topic, participants, maxRounds, caller, recurrence)` enforces `maxParticipants <= 4`, `maxRounds <= 6`, and rejects any recurring schedule unless `jeffAttending == true`. Persists transcript, synthesized action items, and decision record to SQLite and attaches links to referenced cards/specs.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Three spaces: Private rooms
- Dec 21 #12 (Ad-hoc meetings in private rooms; no recurring meetings without Jeff)

## Dependencies

- **Depends on:** `VO-003`, `VO-018`
- **Blocks:** None

## Acceptance Criteria

- [ ] Creating a recurring meeting without `jeffAttending == true` returns `ErrRecurringMeetingForbidden`.
- [ ] Meetings terminate deterministically at `maxRounds` or consensus token and log total token/shadow USD cost.
- [ ] Structured outcome writes back to the linked ticket/spec event log.
- [ ] Room releases all seats back to their desks immediately on adjourn.

## QA Handoff Verification

Run `go test -race ./internal/office/... -run TestMeeting` using mock streaming sessions.
