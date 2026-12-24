---
id: "CO-013"
title: "Create Boss / Orchestrator Charter and 6 Cheap Decision Helpers"
milestone: "M2"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Boss"
agy_model: "gemini-4-carbon-high"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["cmd/kairon/templates/kiro/agents/krew-lead.json", "cmd/kairon/templates/kiro/agents/krew-lead-prompt.md"]
depends_on: ["CO-012"]
blocks: ["CO-016", "CO-017"]
---

# CO-013: Create Boss / Orchestrator Charter and 6 Cheap Decision Helpers

**Owner:** Boss | **Model:** `gemini-4-carbon-high` | **Size:** 5 pts  
**Depends on:** `CO-012` | **Unblocks:** `CO-016`, `CO-017`

## What we're building

Turn Kairon's `krew-lead` into the Boss / Orchestrator charter that assigns and tracks work without writing production code or merging. Add 6 tiny, cheap `gemini-helium-low` helper calls to route, size, and check risks fast.

## How it works

Add `charters/boss/charter.yaml`, prompt, and 6 strict `--json-schema` helpers in `internal/boss/helpers.go`: `route_department`, `fast_lane_classify` (`Trivial` / `Standard` / `Architectural`), `decomposition_check`, `risk_triage` (flags money, external actions, deletion, or public changes for the CEO gate), `conflict_detector` (checks active board overlap), and `knock_pattern_check`. Run helpers through `inference.NameAgyCLI` on `gemini-helium-low` (or `gemini-3.5-flash-lite` shadow mode). Save every helper output and real outcome in SQLite so auditors can measure accuracy.

## Existing code to build on

- `cmd/kairon/templates/kiro/agents/krew-lead.json`
- `cmd/kairon/templates/kiro/agents/krew-lead-prompt.md`

## Done when

- [ ] Compiled Boss charter blocks writing production `src/`, merging PRs, editing peer desks, or expanding any charter's tools.
- [ ] All 6 helpers enforce strict JSON Schemas and save `(helper_name, input_hash, output_json, model, tokens)` in SQLite.
- [ ] `Trivial` fast-lane tickets skip Architect spec writing while still requiring QA.
- [ ] Helper tests pass using a stub backend with fixed routing fixtures.

## How to test

Run `go test -race ./internal/boss/... ./internal/charter/...`. Confirm write blocks and all 6 JSON-Schema helpers pass.

<details>
<summary>Vision notes</summary>

- Dec 21 #15 (Boss / Orchestrator role charter & decision helpers)
- Dec 21 #19 (Tiered delegation for narrow helpers)
</details>
