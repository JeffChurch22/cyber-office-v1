---
id: "CO-011"
title: "Add Agent Succession Modes (Inherit, Archive, or Selective)"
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
depends_on: ["CO-007", "CO-008"]
blocks: ["CO-022"]
---

# CO-011: Add Agent Succession Modes (Inherit, Archive, or Selective)

**Owner:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-007`, `CO-008` | **Unblocks:** `CO-022`

## What we're building

When you replace a permanent agent, let you pick what the new agent keeps: the full desk, a clean desk with the old one boxed up, or only the folders you choose.

## How it works

Create `internal/office/succession.go`. Require `decisionBy == "ceo"` (block Boss or Auditor from running it alone). Support 3 modes: `inherit` (keep `.office/desks/<seat>/` and `conversation_id`, with an optional handover note); `archive` (move the old desk and chat metadata to `.office/archives/desks/<seat>-<timestamp>/`, make a clean desk with `HANDOVER.md`, and start a new `conversation_id`); `selective` (copy chosen folders like `references/` and archive the rest like `scratch/` and `notes/`). Add `GrantArchiveRead(seatID, archiveID, reason)` and log every archive read to `events`.

## Done when

- [ ] Non-CEO calls to `ExecuteSuccession` fail with `ErrCEOApprovalRequired`.
- [ ] `archive` moves all old files safely into `.office/archives/` and rotates `conversation_id`.
- [ ] `selective` copies only chosen drawers and archives everything else.
- [ ] A replacement agent can read an archived desk only after a logged permission grant.

## How to test

Run `go test -race ./internal/office/... -run TestSuccession`. Confirm all 3 modes, non-CEO refusal, and logged archive reads pass.

<details>
<summary>Vision notes</summary>

- Dec 21 #2 (Succession: replacing a permanent agent — Inherit / Archive / Selective)
</details>
