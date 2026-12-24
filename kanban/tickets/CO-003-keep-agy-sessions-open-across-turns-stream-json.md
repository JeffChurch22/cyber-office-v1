---
id: "CO-003"
title: "Keep agy Sessions Open Across Turns (stream-json)"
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

# CO-003: Keep agy Sessions Open Across Turns (stream-json)

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-002` | **Unblocks:** `CO-005`, `CO-020`

## What we're building

Keep each agent's `agy` process running between messages instead of restarting it every turn. This lets permanent staff remember context and stream live progress updates to desk screens.

## How it works

Add `internal/session/agystream.go` based on `internal/session/planner.go`. Start `agy --input-format stream-json --output-format stream-json [--conversation <id>] [--model <slug>] [--effort <lvl>] [--agent <role>]`. It sends and receives one JSON message per line (NDJSON). Send `{"event":"user","message":{"content":"..."}}` lines to stdin. Forward `init`, `step_update` (`ACTIVE`/`DONE`, `text_delta`, `tool_info`, `subagent_info`, `usage`), and per-turn `result` events to listeners. Treat `num_turns`, `duration_seconds`, and `usage` as running totals across the session, and return each turn's `response` separately. Close cleanly when stdin hits EOF.

## Existing code to build on

- `internal/inference/inference.go`
- `internal/session/planner.go`

## Done when

- [ ] Mock test sends 3 prompts to one subprocess and gets 1 `init` and 3 `result` events with the same `conversation_id`.
- [ ] Reopening a closed session passes `--conversation <id>` and picks up the saved chat.
- [ ] Bad or unsupported input lines (`control_request`, slash commands) fail with a clear error before writing.
- [ ] Live `step_update` events reach listeners without stalling stdout reading.

## How to test

Run `go test -race ./internal/session/... ./internal/inference/...`. All tests pass, including running-total math and clean EOF shutdown.

<details>
<summary>Vision notes</summary>

- Staff vs. contractors (permanent staff continuity and memory)
- Dec 21 #1 (Permanent desk continuity)
</details>
