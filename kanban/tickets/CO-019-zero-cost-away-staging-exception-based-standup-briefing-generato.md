---
id: "CO-019"
title: "Zero-Cost Away Staging & Exception-Based Standup Briefing Generator"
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

# CO-019: Zero-Cost Away Staging & Exception-Based Standup Briefing Generator

**Milestone:** `M3` — Multi-Board Engine, Staging & Two-Person Audit Firm  
**Department:** Charters & Audit Firm  
**Owner Role:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Implement the zero-token staging engine: nothing simulates while Jeff is away; when Jeff enters or calls `standup`, the office reads the SQLite event log since `last_presence_at` to position avatars, surface sticky-note blockers, clear closed contractors, and produce an exception-only briefing.

## Technical Spec

Create `internal/office/staging.go`. `BuildSceneSnapshot(now)` consumes `events` + active `seats` + `board_cards` + `knocks` with zero LLM calls, returning deterministic desk poses (`working`, `idle`, `blocked`, `at_whiteboard`, `knocking`, `absent_contractor`), sticky-note locations, and active contractor hot desks. `GenerateStandup(since)` compiles structured exception buckets (Blocked, Aging, Decisions Needed, Shipped Since Last Visit) directly from SQLite, optionally summarizing prose via one `gemini-helium-low` call only when requested.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Presence: first-person, third-person, and while Jeff is away (staging trick)
- Dec 21 #12 (Async by default; standup scene on entry / on demand)

## Dependencies

- **Depends on:** `CO-007`, `CO-018`
- **Blocks:** `CO-023`

## Acceptance Criteria

- [ ] `BuildSceneSnapshot` invokes zero LLM backends and runs deterministically from any historical event log.
- [ ] Closed contractor tickets disappear from the staged hot-desk cluster on entry.
- [ ] Standup briefing omits unchanged routine cards and surfaces only blocked, aging, CEO-decision, and newly shipped items.
- [ ] Updating `last_presence_at` advances the delta cursor cleanly for the next visit.

## QA Handoff Verification

Run `go test -race ./internal/office/... -run 'TestStaging|TestStandup'` with a nil inference backend asserting zero LLM calls for scene staging.
