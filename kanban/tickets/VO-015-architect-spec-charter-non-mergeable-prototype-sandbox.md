---
id: "VO-015"
title: "Architect / Spec Charter & Non-Mergeable Prototype Sandbox"
milestone: "M2"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P1"
fast_lane_class: "Standard"
owner_role: "Architect"
agy_model: "gemini-4-carbon-high"
estimate_pts: 3
kairon_action: "adapt"
kairon_paths: ["cmd/kairon/templates/kiro/agents/architect.json", "cmd/kairon/templates/kiro/agents/architect-prompt.md", "internal/guard/structural.go", ".kairon/specs"]
depends_on: ["VO-012"]
blocks: []
---

# VO-015: Architect / Spec Charter & Non-Mergeable Prototype Sandbox

**Milestone:** `M2` — Role Charters, Tiered Delegation & Governance Gates  
**Department:** Charters & Audit Firm  
**Owner Role:** Architect | **Model:** `gemini-4-carbon-high` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `adapt`

## Summary

Port Kairon's `architect` agent, structural guards, and `.kairon/specs/` workflow into a fenced `architect` charter that owns specs, contracts, and technical decision records without competing with Boss ticket assignment or touching production code.

## Technical Spec

Author `charters/architect/charter.yaml` + prompt. Allow writes only in `.kairon/specs/`, `docs/adr/`, personal desk (drafts & rejected alternatives), and `.office/prototypes/<ticket>/` (marked non-mergeable and rejected by `internal/handoff`). Add spec proportionality rule (`Trivial`: skipped; `Standard`: concise contract; `Architectural`: full ADR). Add 3 `gemini-helium-low` helpers: `tradeoff_comparer`, `spec_gap_checker`, and `contract_consistency_checker`. Spec edits after build start bump `spec_version` and post a card announcement event.

## Kairon Reference Paths

- `cmd/kairon/templates/kiro/agents/architect.json`
- `cmd/kairon/templates/kiro/agents/architect-prompt.md`
- `internal/guard/structural.go`
- `.kairon/specs`

## Vision Doc Traceability

- Dec 21 #17 (Architect / Spec charter — approved by Jeff)

## Dependencies

- **Depends on:** `VO-012`
- **Blocks:** None

## Acceptance Criteria

- [ ] Architect cannot assign tickets, merge code, or write outside specs/ADR/prototype/desk paths.
- [ ] `internal/handoff` refuses any branch containing files under `.office/prototypes/`.
- [ ] Modifying a published spec after ticket build start auto-increments `spec_version` and emits `spec.updated` on all linked cards.
- [ ] All 3 decision helpers validate structured JSON outputs via `internal/guard/structural.go`.

## QA Handoff Verification

Run `go test -race ./internal/charter/... ./internal/guard/... ./internal/handoff/... -run 'Architect|Prototype|Spec'`.
