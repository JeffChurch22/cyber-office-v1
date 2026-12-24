---
id: "CO-018"
title: "Build Three-Board View Engine (Roll-Up, Company, and Department)"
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
depends_on: ["CO-007", "CO-009"]
blocks: ["CO-019", "CO-020", "CO-023", "CO-028"]
---

# CO-018: Build Three-Board View Engine (Roll-Up, Company, and Department)

**Owner:** Backend Lead | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-007`, `CO-009` | **Unblocks:** `CO-019`, `CO-020`, `CO-023`, `CO-028`

## What we're building

Build one shared set of SQLite queries that power the Roll-Up, Company, and Department Kanban boards so they always match. Move cards automatically when real work events happen and flag stuck cards.

## How it works

Create `internal/board/projections.go` with three views: `SummaryRollup()` (counts by department, milestone, blocked/alerted, and card age), `CompanyBoard()` (every card with owner badge and risk tag), and `DepartmentBoard(dept)` (only one department's cards). Move cards automatically on `handoff.submitted`, `qa.passed`, `qa.failed`, `merge.completed`, and `worktree.created` events—no extra manual 'move card' tool. Emit `board.human_alert` when a card is blocked or too old, and `board.agent_trigger` when a card becomes `Ready`.

## Done when

- [ ] A status change shows the exact same state on Roll-Up, Company, and Department boards in the same snapshot.
- [ ] Aging cards escalate cleanly from `normal` -> `aging` -> `stale_alert` based on time in column.
- [ ] Work events move cards automatically without agents calling a separate API.
- [ ] Filters by milestone, role, fast-lane class, and alert status run in <10ms on 500 seeded cards.

## How to test

Run `go test -race ./internal/board/...`. Confirm all 3 boards never disagree, aging escalates, and hooks auto-move cards.

<details>
<summary>Vision notes</summary>

- Dec 21 #11 (Two commons boards + department boards; single underlying state; triggers & alerts)
</details>
