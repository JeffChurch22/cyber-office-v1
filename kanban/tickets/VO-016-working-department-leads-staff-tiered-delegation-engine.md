---
id: "VO-016"
title: "Working Department Leads, Staff & Tiered Delegation Engine"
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
depends_on: ["VO-012", "VO-013", "VO-014"]
blocks: ["VO-032"]
---

# VO-016: Working Department Leads, Staff & Tiered Delegation Engine

**Milestone:** `M2` — Role Charters, Tiered Delegation & Governance Gates  
**Department:** Charters & Audit Firm  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `adapt`

## Summary

Split Kairon's `builder` into `frontend-lead`, `backend-lead`, and `staff` charters wired to a deterministic tiered delegation engine: heavy-tier leads handle hard work and pre-review, delegating simple subtasks down-tier to `Hydrogen`/`Helium` and escalating failures up-tier rather than retrying sideways.

## Technical Spec

Create `charters/frontend-lead/`, `charters/backend-lead/`, `charters/staff/`, and `internal/delegation/router.go`. Depth capped strictly at `Boss -> Lead -> Staff/Helper` (max 3 tiers). Track parent attribution so the Lead's face stays on the card during sub-delegation. On down-tier failure (`QA_FAIL` or check failure), `EscalateUpTier()` automatically bumps the subtask model (`gemini-helium-medium` -> `gemini-4-hydrogen-medium` -> `gemini-4-neon-high` -> `gemini-4-carbon-high`) and logs the mis-estimate back to Boss's estimation stats instead of retrying sideways.

## Kairon Reference Paths

- `cmd/kairon/templates/kiro/agents/builder.json`
- `cmd/kairon/templates/kiro/agents/builder-prompt.md`

## Vision Doc Traceability

- Dec 21 #18 (Working Department Lead template — frontend/backend)
- Dec 21 #19 (Tiered delegation as general office principle)
- Dec 21 #20 (Staff practitioner charter)

## Dependencies

- **Depends on:** `VO-012`, `VO-013`, `VO-014`
- **Blocks:** `VO-032`

## Acceptance Criteria

- [ ] Department territory globs separate `web/**` (Frontend) from Go/SQLite `cmd/**`, `internal/**` (Backend), with read-only access to cross-department contracts.
- [ ] Depth cap rejects spawning beyond `Boss -> Lead -> Staff/Helper`.
- [ ] Failed down-tier subtask escalates strictly up one tier and records `delegation.escalated` with the original difficulty estimate.
- [ ] Lead pre-review gate must stamp `pre_review_ok` before a Staff card enters the QA Handoff Tray.

## QA Handoff Verification

Run `go test -race ./internal/delegation/...` verifying up-tier escalation, depth-cap rejection, cross-department write denial, and mandatory lead pre-review.
