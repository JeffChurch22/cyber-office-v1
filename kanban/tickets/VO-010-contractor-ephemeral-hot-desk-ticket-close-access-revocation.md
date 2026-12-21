---
id: "VO-010"
title: "Contractor Ephemeral Hot-Desk & Ticket-Close Access Revocation"
milestone: "M1"
department: "Governance & State"
status: "Backlog"
priority: "P1"
fast_lane_class: "Standard"
owner_role: "Staff (Down-Tier)"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-008"]
blocks: ["VO-033"]
---

# VO-010: Contractor Ephemeral Hot-Desk & Ticket-Close Access Revocation

**Milestone:** `M1` — Office State Spine & Three-Way Territory  
**Department:** Governance & State  
**Owner Role:** Staff (Down-Tier) | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Implement the contractor engagement lifecycle so returning specialist characters (media, 3D, audio, niche) retain identity metadata but only receive a scoped hot-desk, worktree, and tool grant during an active approved ticket—and lose all access automatically when the ticket closes.

## Technical Spec

Create `internal/territory/contractor.go` backed by `contractor_grants` in SQLite. `Engage(contractorID, ticketID, scopeGlobs, budgetCeilingUSD, approvedBy)` enforces Boss spending ceiling (escalating above-ceiling requests to CEO knock queue), provisions `.worktrees/contractor-<ticket>/`, and issues a scoped time/ticket-bound grant token checked by `PathAuthorizer`. `RevokeOnClose(ticketID)` expires the grant immediately, archives the workspace tarball into `.office/archives/tickets/<ticket>/`, removes the active worktree, and logs `contractor.access_revoked`.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Staff vs. contractors
- Dec 21 #1 (Per-ticket access revoked on close)
- Dec 21 #20 (Contractor / on-call specialist charter)

## Dependencies

- **Depends on:** `VO-008`
- **Blocks:** `VO-033`

## Acceptance Criteria

- [ ] Unengaged contractor cannot read or write any project file via `PathAuthorizer`.
- [ ] Engagement above the configured Boss ceiling blocks provisioning and queues a CEO approval knock.
- [ ] Closing the ticket immediately invalidates the grant token, removes the worktree, and preserves deliverables only in the Handoff Tray + archive.
- [ ] Re-engaging the same contractor on a second ticket creates a fresh grant without leaking prior ticket workspace files.

## QA Handoff Verification

Run `go test -race ./internal/territory/... -run TestContractor` verifying pre-engagement denial, ceiling enforcement, immediate revocation on close, and zero cross-ticket leak.
