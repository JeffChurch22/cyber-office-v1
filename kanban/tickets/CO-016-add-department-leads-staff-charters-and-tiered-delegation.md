---
id: "CO-016"
title: "Add Department Leads, Staff Charters, and Tiered Delegation"
milestone: "M2"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["cmd/kairon/templates/kiro/agents/builder.json", "cmd/kairon/templates/kiro/agents/builder-prompt.md"]
depends_on: ["CO-012", "CO-013", "CO-014"]
blocks: ["CO-032"]
---

# CO-016: Add Department Leads, Staff Charters, and Tiered Delegation

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-012`, `CO-013`, `CO-014` | **Unblocks:** `CO-032`

## What we're building

Split Kairon's `builder` into `frontend-lead`, `backend-lead`, and `staff` charters. Smart leads send simple subtasks to cheaper models (tiered delegation), and failed subtasks move up a tier instead of looping sideways.

## How it works

Create `charters/frontend-lead/`, `charters/backend-lead/`, `charters/staff/`, and `internal/delegation/router.go`. Limit chain depth to 3 levels: `Boss -> Lead -> Staff/Helper`. Keep the Lead's name on the card when delegating. When a down-tier subtask fails checks or QA, `EscalateUpTier()` moves it up one model (`gemini-helium-medium` -> `gemini-4-hydrogen-medium` -> `gemini-4-neon-high` -> `gemini-4-carbon-high`) and logs the miss back to Boss's sizing stats instead of retrying sideways.

## Existing code to build on

- `cmd/kairon/templates/kiro/agents/builder.json`
- `cmd/kairon/templates/kiro/agents/builder-prompt.md`

## Done when

- [ ] Frontend (`web/**`) and Backend (`cmd/**`, `internal/**`) can edit only their own folders, with read-only access to shared contracts.
- [ ] Spawning deeper than `Boss -> Lead -> Staff/Helper` is rejected.
- [ ] Failed down-tier subtasks escalate strictly up-tier by one step and log `delegation.escalated`.
- [ ] A Staff card cannot enter the QA Handoff Tray without the Lead stamping `pre_review_ok`.

## How to test

Run `go test -race ./internal/delegation/...`. Confirm up-tier escalation, 3-level depth cap, cross-department write denial, and required Lead pre-review.

<details>
<summary>Vision notes</summary>

- Dec 21 #18 (Working Department Lead template — frontend/backend)
- Dec 21 #19 (Tiered delegation as general office principle)
- Dec 21 #20 (Staff practitioner charter)
</details>
