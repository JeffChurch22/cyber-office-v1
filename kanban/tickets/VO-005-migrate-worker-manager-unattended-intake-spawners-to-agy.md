---
id: "VO-005"
title: "Migrate Worker Manager & Unattended Intake Spawners to agy"
milestone: "M0"
department: "Platform & Harness"
status: "Backlog"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-medium"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["internal/agent/manager.go", "internal/planner/run.go"]
depends_on: ["VO-002", "VO-003"]
blocks: ["VO-008", "VO-012"]
---

# VO-005: Migrate Worker Manager & Unattended Intake Spawners to agy

**Milestone:** `M0` — Fork Foundation & agy Harness Swap  
**Department:** Platform & Harness  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-medium` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `adapt`

## Summary

Switch Kairon's worker manager and unattended intake planner from `kiro-cli chat --trust-all-tools` to `agy` with role-specific model/effort flags and scoped `permissions.allow` policies, keeping provenance-verified `KAIRON_INPUT_DOCUMENT` isolation intact.

## Technical Spec

Refactor `Manager.agentCommand` (`internal/agent/manager.go:512`) to launch `agy` in `--output-format stream-json` mode with `--agent <role>`, `--model <slug>`, `--effort <level>`, and generated per-seat permission rules instead of blanket `--trust-all-tools` / `--dangerously-skip-permissions`. Refactor `planner.AutomatedCommand` (`internal/planner/run.go:41`) to invoke `agy -p --agent planner-automated --output-format json --json-schema <stage-output>`. Parse NDJSON `step_update` lines into structured `OutputCapture` events while preserving raw log files and `KAIRON_INPUT_DOCUMENT` untrusted-data framing.

## Kairon Reference Paths

- `internal/agent/manager.go`
- `internal/planner/run.go`

## Vision Doc Traceability

- Dec 21 #14 (Role boundaries & least privilege)
- Dec 21 #19 (Per-seat model selection via agy --model)

## Dependencies

- **Depends on:** `VO-002`, `VO-003`
- **Blocks:** `VO-008`, `VO-012`

## Acceptance Criteria

- [ ] Zero production code paths in `internal/agent` or `internal/planner` invoke `kiro-cli`.
- [ ] Every spawned worker carries `--agent`, `--model`, `--effort`, and scoped permission configuration; `--dangerously-skip-permissions` is rejected outside explicit test sandboxes.
- [ ] Unattended planner intake uses `--json-schema` and still routes through `internal/boundary` provenance hash checks before any worktree creation.
- [ ] Structured `step_update` events are captured alongside plain logs in `OutputCapture`.

## QA Handoff Verification

Run `go test -race ./internal/agent/... ./internal/planner/... ./internal/boundary/...` and `rg 'kiro-cli' internal/agent internal/planner` confirming zero runtime invocations remain.
