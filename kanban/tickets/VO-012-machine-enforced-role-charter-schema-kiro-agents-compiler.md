---
id: "VO-012"
title: "Machine-Enforced Role Charter Schema & .kiro -> .agents Compiler"
milestone: "M2"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Architect"
agy_model: "gemini-4-carbon-high"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["cmd/kairon/templates/kiro/agents/documenter.json", "cmd/kairon/templates/kiro/agents/planner.json", "cmd/kairon/templates/kiro/agents/planner-automated.json", "internal/eval/audit.go"]
depends_on: ["VO-005", "VO-008"]
blocks: ["VO-013", "VO-014", "VO-015", "VO-016", "VO-022"]
---

# VO-012: Machine-Enforced Role Charter Schema & .kiro -> .agents Compiler

**Milestone:** `M2` — Role Charters, Tiered Delegation & Governance Gates  
**Department:** Charters & Audit Firm  
**Owner Role:** Architect | **Model:** `gemini-4-carbon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `adapt`

## Summary

Replace loosely coupled `.kiro/agents/*.json` manifests with a strict, auditable `charters/<role>/charter.yaml` + prompt format that compiles directly into Antigravity `.agents/agents/<role>/agent.md` definitions and deterministic runtime policy guards.

## Technical Spec

Create `internal/charter/` defining schema for all 9 Vision template fields: `mission`, `authority`, `tools` (allowlist), `territory` (`read_globs`, `write_globs`, `forbidden_globs`), `subagents` (`allowed`, `max_depth`, `down_tier_models`), `model` (`agy_slug`, `effort`), `budget` (`max_usd_per_ticket`, `knock_budget`), `escalation`, `forbidden`, and `audit_metrics`. Compiler emits `.agents/agents/<role>/agent.md` with valid YAML frontmatter (using exact Antigravity tool names) and RTCC-structured body validated against `internal/eval/audit.go` heading rules. Also generates runtime `permissions.allow` and `PathAuthorizer` rules so every `forbidden` line is enforced in code.

## Kairon Reference Paths

- `cmd/kairon/templates/kiro/agents/documenter.json`
- `cmd/kairon/templates/kiro/agents/planner.json`
- `cmd/kairon/templates/kiro/agents/planner-automated.json`
- `internal/eval/audit.go`

## Vision Doc Traceability

- Dec 21 #14 (Roles before personalities; auditable charter template)

## Dependencies

- **Depends on:** `VO-005`, `VO-008`
- **Blocks:** `VO-013`, `VO-014`, `VO-015`, `VO-016`, `VO-022`

## Acceptance Criteria

- [ ] Invalid or misspelled tool names, unknown `agy` model slugs, or missing charter sections fail compilation loudly.
- [ ] Compiler outputs valid `.agents/agents/<role>/agent.md` + `permissions.json` + territory policy structs from a single `charter.yaml`.
- [ ] RTCC structure check (`Role`, `Task`, `Context`, `Constraints`) passes for every compiled prompt.
- [ ] Personality/skin fields live in an optional separate overlay file so swapping personality never alters permissions.

## QA Handoff Verification

Run `go test -race ./internal/charter/...` verifying schema rejection on missing fields/typos, deterministic compilation output, and personality-overlay isolation.
