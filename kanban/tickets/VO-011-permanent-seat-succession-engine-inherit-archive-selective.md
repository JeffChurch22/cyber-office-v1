---
id: "VO-011"
title: "Permanent Seat Succession Engine (Inherit / Archive / Selective)"
milestone: "M1"
department: "Governance & State"
status: "Backlog"
priority: "P1"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-007", "VO-008"]
blocks: ["VO-022"]
---

# VO-011: Permanent Seat Succession Engine (Inherit / Archive / Selective)

**Milestone:** `M1` — Office State Spine & Three-Way Territory  
**Department:** Governance & State  
**Owner Role:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Implement the staged succession ceremony when Jeff replaces a permanent agent: choose per replacement whether the successor inherits the desk intact, starts clean with the predecessor boxed into retrievable storage plus a handover brief, or selectively inherits chosen drawers.

## Technical Spec

Create `internal/office/succession.go`. Require `decisionBy == "ceo"` (reject Boss/Auditor autonomous execution). Support modes: `inherit` (preserve `.office/desks/<seat>/` + `conversation_id`, optionally prepend handover note), `archive` (move desk + conversation metadata into `.office/archives/desks/<seat>-<timestamp>/`, create clean desk + `HANDOVER.md`, generate fresh `conversation_id`), and `selective` (copy explicitly selected subdirs like `references/` while archiving `scratch/` and `notes/`). Expose `GrantArchiveRead(seatID, archiveID, reason)` logging every read to `events`.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 21 #2 (Succession: replacing a permanent agent — Inherit / Archive / Selective)

## Dependencies

- **Depends on:** `VO-007`, `VO-008`
- **Blocks:** `VO-022`

## Acceptance Criteria

- [ ] Non-CEO callers attempting `ExecuteSuccession` fail with `ErrCEOApprovalRequired`.
- [ ] `archive` mode moves all predecessor files intact into `.office/archives/` and rotates `conversation_id`.
- [ ] `selective` mode copies only chosen drawers and archives unselected drawers cleanly.
- [ ] Successor accessing an archived desk succeeds only after explicit logged permission grant.

## QA Handoff Verification

Run `go test -race ./internal/office/... -run TestSuccession` verifying all 3 modes, non-CEO refusal, and logged archive read-back.
