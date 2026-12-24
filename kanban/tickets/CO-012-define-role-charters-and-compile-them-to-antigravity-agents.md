---
id: "CO-012"
title: "Define Role Charters and Compile Them to Antigravity Agents"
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
depends_on: ["CO-005", "CO-008"]
blocks: ["CO-013", "CO-014", "CO-015", "CO-016", "CO-022"]
---

# CO-012: Define Role Charters and Compile Them to Antigravity Agents

**Owner:** Architect | **Model:** `gemini-4-carbon-high` | **Size:** 5 pts  
**Depends on:** `CO-005`, `CO-008` | **Unblocks:** `CO-013`, `CO-014`, `CO-015`, `CO-016`, `CO-022`

## What we're building

Replace loose `.kiro/agents/*.json` files with one strict `charters/<role>/charter.yaml` format. A compiler turns each charter into an Antigravity `.agents/agents/<role>/agent.md` file plus real code-enforced permission rules.

## How it works

Create `internal/charter/` with fields for: `mission`, `authority`, `tools` (allowlist), `territory` (`read_globs`, `write_globs`, `forbidden_globs`), `subagents` (`allowed`, `max_depth`, `down_tier_models`), `model` (`agy_slug`, `effort`), `budget` (`max_usd_per_ticket`, `knock_budget`), `escalation`, `forbidden`, and `audit_metrics`. The compiler outputs `.agents/agents/<role>/agent.md` (exact Antigravity tool names + YAML frontmatter) with an RTCC body (`Role`, `Task`, `Context`, `Constraints`) checked by `internal/eval/audit.go`. It also emits `permissions.json` and `PathAuthorizer` rules so every `forbidden` line is enforced by Go code. Keep optional personalities and skins in a separate file so personality changes can never alter permissions.

## Existing code to build on

- `cmd/kairon/templates/kiro/agents/documenter.json`
- `cmd/kairon/templates/kiro/agents/planner.json`
- `cmd/kairon/templates/kiro/agents/planner-automated.json`
- `internal/eval/audit.go`

## Done when

- [ ] Typos in tool names, unknown `agy` model slugs, or missing sections fail compilation with clear errors.
- [ ] One `charter.yaml` outputs valid `.agents/agents/<role>/agent.md`, `permissions.json`, and territory policy structs.
- [ ] Every compiled prompt passes the RTCC heading check (`Role`, `Task`, `Context`, `Constraints`).
- [ ] Swapping a separate personalities overlay file never changes permissions.

## How to test

Run `go test -race ./internal/charter/...`. Confirm bad schemas fail loudly, output stays consistent, and personality overlays stay isolated.

<details>
<summary>Vision notes</summary>

- Dec 21 #14 (Roles before personalities; auditable charter template)
</details>
