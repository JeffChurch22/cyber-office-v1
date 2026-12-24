---
id: "CO-005"
title: "Switch Worker and Intake Spawners to agy"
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
depends_on: ["CO-002", "CO-003"]
blocks: ["CO-008", "CO-012"]
---

# CO-005: Switch Worker and Intake Spawners to agy

**Owner:** Backend Lead | **Model:** `gemini-4-neon-medium` | **Size:** 5 pts  
**Depends on:** `CO-002`, `CO-003` | **Unblocks:** `CO-008`, `CO-012`

## What we're building

Move the worker manager and automated ticket intake off `kiro-cli chat --trust-all-tools` onto `agy`. Pass each role's model, effort, and safe permission rules while keeping untrusted issue text isolated.

## How it works

Update `Manager.agentCommand` (`internal/agent/manager.go:512`) to run `agy` with `--output-format stream-json`, `--agent <role>`, `--model <slug>`, `--effort <level>`, and per-seat `permissions.allow` rules. Stop using blanket `--trust-all-tools` or `--dangerously-skip-permissions`. Update `planner.AutomatedCommand` (`internal/planner/run.go:41`) to run `agy -p --agent planner-automated --output-format json --json-schema <stage-output>`. Parse NDJSON `step_update` lines into `OutputCapture` events. Keep raw log files and the `KAIRON_INPUT_DOCUMENT` wrapper for untrusted issue text.

## Existing code to build on

- `internal/agent/manager.go`
- `internal/planner/run.go`

## Done when

- [ ] No production code in `internal/agent` or `internal/planner` calls `kiro-cli`.
- [ ] Every worker runs with `--agent`, `--model`, `--effort`, and scoped permissions; `--dangerously-skip-permissions` is blocked outside test sandboxes.
- [ ] Automated intake uses `--json-schema` and still passes `internal/boundary` hash checks before creating a worktree.
- [ ] `OutputCapture` saves structured `step_update` events alongside plain text logs.

## How to test

Run `go test -race ./internal/agent/... ./internal/planner/... ./internal/boundary/...` and `rg 'kiro-cli' internal/agent internal/planner`. Tests pass and zero runtime `kiro-cli` calls remain.

<details>
<summary>Vision notes</summary>

- Dec 21 #14 (Role boundaries & least privilege)
- Dec 21 #19 (Per-seat model selection via agy --model)
</details>
