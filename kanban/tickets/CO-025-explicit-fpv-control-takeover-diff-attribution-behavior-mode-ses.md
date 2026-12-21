---
id: "CO-025"
title: "Explicit FPV Control Takeover, Diff Attribution & Behavior-Mode Session Bridge"
milestone: "M4"
department: "Daemon & Takeover API"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 8
kairon_action: "extend"
kairon_paths: ["internal/acp/client.go", "internal/agent/manager.go"]
depends_on: ["CO-004", "CO-023", "CO-024"]
blocks: ["CO-030"]
---

# CO-025: Explicit FPV Control Takeover, Diff Attribution & Behavior-Mode Session Bridge

**Milestone:** `M4` — Local Office Daemon & FPV Takeover API  
**Department:** Daemon & Takeover API  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 8 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `extend`

## Summary

Orchestrate explicit control handoffs at any workstation: pause the agent's `agy` turn when Jeff takes the keyboard, apply Jeff's in-the-moment behavior choice (`watch_quietly`, `narrate`, `step_away`), stream optional over-the-shoulder ACP commentary, and feed Jeff's exact attributed `git diff` back when control returns.

## Technical Spec

Create `internal/server/takeover.go`. State machine: `viewing -> ceo_driving -> returning -> agent_resumed`. `POST /api/seats/:id/takeover` accepts `{mode: watch_quietly|narrate|step_away}` (defaulting to `seat_preferences.last_takeover_mode`), cancels/pauses the active turn cleanly, snapshots baseline worktree commit/tree hash, and logs mode choice to `events` (explicitly queryable by Auditors as trust telemetry). Allow mid-session `PATCH /api/seats/:id/takeover/mode` without standing up. In `narrate` mode, send throttled read-only diff snippets over `agy acp` for short over-the-shoulder notes. `POST /api/seats/:id/handback` computes `git diff <snapshot>..working_tree`, attributes edits to `actor: "ceo"`, and injects a concise structured diff block into the resumed agent turn.

## Kairon Reference Paths

- `internal/acp/client.go`
- `internal/agent/manager.go`

## Vision Doc Traceability

- Dec 21 #6 (View or live takeover at workstation; attributed diff feedback)
- Dec 21 #7 (Agent behavior while Jeff drives: watch / narrate / step away; remembered default & audit signal)

## Dependencies

- **Depends on:** `CO-004`, `CO-023`, `CO-024`
- **Blocks:** `CO-030`

## Acceptance Criteria

- [ ] No edits occur from the agent while desk state is `ceo_driving` (race-free turn pause verified).
- [ ] Switching behavior mode mid-session updates runtime behavior immediately and updates the per-seat remembered default.
- [ ] Hand-back produces an exact unified diff attributed to `ceo` and passes it into the resumed `agy` session prompt.
- [ ] Audit query returns per-seat counts of `watch_quietly` / `narrate` / `step_away` choices.

## QA Handoff Verification

Run `go test -race ./internal/server/... -run TestTakeover` testing simultaneous edit prevention, mid-session mode switch, diff capture accuracy, and audit telemetry logging.
