---
id: "CO-015"
title: "Create Architect / Spec Charter and Non-Mergeable Sandbox"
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
depends_on: ["CO-009", "CO-012"]
blocks: []
---

# CO-015: Create Architect / Spec Charter and Non-Mergeable Sandbox

**Owner:** Architect | **Model:** `gemini-4-carbon-high` | **Size:** 3 pts  
**Depends on:** `CO-009`, `CO-012` | **Unblocks:** None

## What we're building

Turn Kairon's `architect` agent into the Architect / Spec charter that owns specs, contracts, and design notes. It can build throwaway prototypes in a locked folder, but it cannot assign tickets or merge code.

## How it works

Add `charters/architect/charter.yaml` and prompt. Allow writes only in `.kairon/specs/`, `docs/adr/`, personal desk (drafts and rejected ideas), and `.office/prototypes/<ticket>/` (non-mergeable; blocked by `internal/handoff`). Scale spec size to the ticket: `Trivial` skips specs, `Standard` gets a short contract, and `Architectural` gets a full ADR. Add 3 `gemini-helium-low` helpers: `tradeoff_comparer`, `spec_gap_checker`, and `contract_consistency_checker`. Editing a published spec after coding starts bumps `spec_version` and posts an announcement event on linked cards.

## Existing code to build on

- `cmd/kairon/templates/kiro/agents/architect.json`
- `cmd/kairon/templates/kiro/agents/architect-prompt.md`
- `internal/guard/structural.go`
- `.kairon/specs`

## Done when

- [ ] Architect cannot assign tickets, merge code, or write outside specs, ADR, prototype, or desk paths.
- [ ] `internal/handoff` rejects any branch that includes files under `.office/prototypes/`.
- [ ] Editing a spec after build start bumps `spec_version` and emits `spec.updated` on linked cards.
- [ ] All 3 helpers validate JSON output through `internal/guard/structural.go`.

## How to test

Run `go test -race ./internal/charter/... ./internal/guard/... ./internal/handoff/... -run 'Architect|Prototype|Spec'`. All checks pass.

<details>
<summary>Vision notes</summary>

- Dec 21 #17 (Architect / Spec charter — approved by Jeff)
</details>
