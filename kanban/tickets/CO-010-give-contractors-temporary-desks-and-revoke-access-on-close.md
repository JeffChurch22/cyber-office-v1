---
id: "CO-010"
title: "Give Contractors Temporary Desks and Revoke Access on Close"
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
depends_on: ["CO-008"]
blocks: ["CO-033"]
---

# CO-010: Give Contractors Temporary Desks and Revoke Access on Close

**Owner:** Staff (Down-Tier) | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-008` | **Unblocks:** `CO-033`

## What we're building

Let specialist contractors (media, 3D, audio, niche help) keep their profile info between jobs, but only grant workspace access during an approved ticket. Remove all access the moment the ticket closes.

## How it works

Create `internal/territory/contractor.go` backed by `contractor_grants` in SQLite. `Engage(contractorID, ticketID, scopeGlobs, budgetCeilingUSD, approvedBy)` enforces the Boss spending cap (sending higher amounts to the CEO knock queue), creates `.worktrees/contractor-<ticket>/`, and issues a scoped grant token tied to that ticket and time window for `PathAuthorizer`. `RevokeOnClose(ticketID)` expires the grant right away, zips the workspace into `.office/archives/tickets/<ticket>/`, deletes the active worktree, and logs `contractor.access_revoked`.

## Done when

- [ ] A contractor with no active ticket cannot read or write any project file through `PathAuthorizer`.
- [ ] Requests over the Boss budget cap pause setup and send a CEO approval knock.
- [ ] Closing a ticket immediately revokes the token, removes the worktree, and keeps deliverables only in the Handoff Tray and archive.
- [ ] Hiring the same contractor again creates a brand-new grant with no leftover files from the old ticket.

## How to test

Run `go test -race ./internal/territory/... -run TestContractor`. Confirm denied pre-hire access, budget cap check, close-time revocation, and zero file leaks.

<details>
<summary>Vision notes</summary>

- Staff vs. contractors
- Dec 21 #1 (Per-ticket access revoked on close)
- Dec 21 #20 (Contractor / on-call specialist charter)
</details>
