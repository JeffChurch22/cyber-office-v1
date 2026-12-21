---
id: "VO-018"
title: "Unified Three-Board Projection Engine (Roll-Up, Company & Department Boards)"
milestone: "M3"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-007", "VO-009"]
blocks: ["VO-019", "VO-020", "VO-023", "VO-028"]
---

# VO-018: Unified Three-Board Projection Engine (Roll-Up, Company & Department Boards)

**Milestone:** `M3` — Multi-Board Engine, Staging & Two-Person Audit Firm  
**Department:** Charters & Audit Firm  
**Owner Role:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Build pure projection queries deriving all three office Kanban views—Commons Summary Roll-Up, Whole Company Board, and Department-Only Boards—from the single SQLite state so boards can never disagree, while flagging stuck-card aging, agent triggers, and CEO alerts.

## Technical Spec

Create `internal/board/projections.go`. Views: `SummaryRollup()` (counts by department, milestone, blocked/alerted, aging histogram), `CompanyBoard()` (all cards across columns with owner avatar/role + risk badges), `DepartmentBoard(dept)` (strict department slice). Auto-move cards as side effects of `handoff.submitted`, `qa.passed`, `qa.failed`, `merge.completed`, and `worktree.created` events—no separate agent bookkeeping tool needed. Emit `board.human_alert` for blocked/aging cards past SLA and `board.agent_trigger` for newly `Ready` cards.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 21 #11 (Two commons boards + department boards; single underlying state; triggers & alerts)

## Dependencies

- **Depends on:** `VO-007`, `VO-009`
- **Blocks:** `VO-019`, `VO-020`, `VO-023`, `VO-028`

## Acceptance Criteria

- [ ] Card status change immediately reflects identically across Roll-Up, Company, and Department projections in the same query snapshot.
- [ ] Stuck-card aging escalates severity (`normal` -> `aging` -> `stale_alert`) based on elapsed time in column.
- [ ] Lifecycle hooks auto-transition cards without requiring agents to manually call a 'move card' API.
- [ ] Filters by milestone, role, fast-lane class, and alert status run in <10ms on 500 seeded cards.

## QA Handoff Verification

Run `go test -race ./internal/board/...` verifying zero divergence across all 3 projections, aging escalation, and automatic lifecycle transitions.
