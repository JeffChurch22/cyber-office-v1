---
id: "CO-003"
title: "Warm Multi-Turn Stream Session Adapter (agy --input-format stream-json)"
milestone: "M0"
department: "Platform & Harness"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["internal/inference/inference.go", "internal/session/planner.go"]
depends_on: ["CO-002"]
blocks: ["CO-005", "CO-020"]
---

# CO-003: Warm Multi-Turn Stream Session Adapter (agy --input-format stream-json)

**Milestone:** `M0` — Fork Foundation & agy Harness Swap  
**Department:** Platform & Harness  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `adapt`

## Summary

Keep warm multi-turn `agy` processes open over NDJSON stdin/stdout and support disk resumption via `--conversation <id>` so permanent seats retain context across turns and emit real-time `step_update` events for workstation screens.

## Technical Spec

Implement a streaming session driver in `internal/session/agystream.go` (adapting `internal/session/planner.go`) launching `agy --input-format stream-json --output-format stream-json [--conversation <id>] [--model <slug>] [--effort <lvl>] [--agent <role>]`. Write `{"event":"user","message":{"content":"..."}}` lines, stream `init`, `step_update` (`ACTIVE`/`DONE`, `text_delta`, `tool_info`, `subagent_info`, `usage`), and per-turn `result` events to subscribers. Treat `num_turns`, `duration_seconds`, and `usage` as cumulative session counters while returning per-turn `response`. Handle graceful EOF close on stdin.

## Kairon Reference Paths

- `internal/inference/inference.go`
- `internal/session/planner.go`

## Vision Doc Traceability

- Staff vs. contractors (permanent staff continuity and memory)
- Dec 21 #1 (Permanent desk continuity)

## Dependencies

- **Depends on:** `CO-002`
- **Blocks:** `CO-005`, `CO-020`

## Acceptance Criteria

- [ ] Multi-turn mock test sends 3 sequential prompts on a single subprocess, verifying 1 `init` event and 3 distinct `result` events preserving `conversation_id`.
- [ ] Resuming a closed session passes `--conversation <id>` and reattaches cleanly to the saved conversation ID.
- [ ] Malformed or unsupported input lines (`control_request`, slash commands inside stream) are rejected before write with clear errors.
- [ ] Live `step_update` events broadcast to registered observer channels without blocking stdout draining.

## QA Handoff Verification

Run `go test -race ./internal/session/... ./internal/inference/...` verifying warm multi-turn streaming, cumulative counter delta math, and graceful EOF shutdown.
