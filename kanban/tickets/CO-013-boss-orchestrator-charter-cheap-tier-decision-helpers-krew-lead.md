---
id: "CO-013"
title: "Boss / Orchestrator Charter & Cheap-Tier Decision Helpers (krew-lead Evolution)"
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

# CO-013: Boss / Orchestrator Charter & Cheap-Tier Decision Helpers (krew-lead Evolution)

**Milestone:** `M2` — Role Charters, Tiered Delegation & Governance Gates  
**Department:** Charters & Audit Firm  
**Owner Role:** Boss | **Model:** `gemini-4-carbon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `adapt`

## Summary

Port Kairon's `krew-lead` into the v1 `boss` charter with zero production code write or merge access, and wire 6 narrow `--json-schema` decision helpers running on `gemini-helium-low` so routing, sizing, risk triage, and conflict checks are fast, cheap, and independently auditable.

## Technical Spec

Author `charters/boss/charter.yaml`, prompt, and 6 JSON-Schema helper specs in `internal/boss/helpers.go`: `route_department`, `fast_lane_classify` (`Trivial` / `Standard` / `Architectural`), `decomposition_check`, `risk_triage` (money/external/deletion/public flags -> CEO gate), `conflict_detector` (active board overlap), and `knock_pattern_check`. Helpers run via `inference.NameAgyCLI` pinned to `gemini-helium-low` (or `gemini-3.5-flash-lite` shadow mode). Record every helper prediction + actual outcome in SQLite for auditor accuracy tracking.

## Kairon Reference Paths

- `cmd/kairon/templates/kiro/agents/krew-lead.json`
- `cmd/kairon/templates/kiro/agents/krew-lead-prompt.md`

## Vision Doc Traceability

- Dec 21 #15 (Boss / Orchestrator role charter & decision helpers)
- Dec 21 #19 (Tiered delegation for narrow helpers)

## Dependencies

- **Depends on:** `CO-012`
- **Blocks:** `CO-016`, `CO-017`

## Acceptance Criteria

- [ ] Compiled Boss charter forbids writing production `src/`, merging PRs, editing peer desks, or expanding any charter's tools.
- [ ] All 6 decision helpers enforce strict JSON Schemas and persist `(helper_name, input_hash, output_json, model, tokens)` in SQLite.
- [ ] Fast-Lane `Trivial` tickets skip Architect spec creation while keeping QA mandatory.
- [ ] Helper unit tests pass using stub inference backend with deterministic routing fixtures.

## QA Handoff Verification

Run `go test -race ./internal/boss/... ./internal/charter/...` verifying forbidden-write enforcement and all 6 JSON-Schema helper contracts.
