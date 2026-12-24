---
id: "CO-025"
title: "Add Desk Control Takeover, Diff Attribution, and Watch Modes"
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

# CO-025: Add Desk Control Takeover, Diff Attribution, and Watch Modes

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 8 pts  
**Depends on:** `CO-004`, `CO-023`, `CO-024` | **Unblocks:** `CO-030`

## What we're building

Handle clean keyboard handoffs at any desk: pause the agent when you take over, follow your chosen mode (`watch_quietly`, `narrate`, or `step_away`), and pass back an exact diff showing what you changed when you hand the keyboard back.

## How it works

Create `internal/server/takeover.go` with state flow `viewing -> ceo_driving -> returning -> agent_resumed`. `POST /api/seats/:id/takeover` takes `{mode: watch_quietly|narrate|step_away}` (defaulting to `seat_preferences.last_takeover_mode`), pauses the agent's `agy` turn, snapshots the worktree hash, and logs the choice to `events` (for Auditor trust metrics). `PATCH /api/seats/:id/takeover/mode` lets you switch modes without standing up. In `narrate` mode, send throttled read-only diff snippets over `agy acp` for short commentary. `POST /api/seats/:id/handback` computes `git diff <snapshot>..working_tree`, tags edits as `actor: "ceo"`, and sends the diff back to the resumed agent turn.

## Existing code to build on

- `internal/acp/client.go`
- `internal/agent/manager.go`

## Done when

- [ ] No agent edits happen while the desk is in `ceo_driving` (race-free pause).
- [ ] Switching modes mid-session takes effect right away and updates that seat's saved default.
- [ ] Hand-back builds an exact unified diff tagged `actor: "ceo"` and passes it to the resumed `agy` turn.
- [ ] Auditor query returns per-seat counts of `watch_quietly`, `narrate`, and `step_away` choices.

## How to test

Run `go test -race ./internal/server/... -run TestTakeover`. Confirm edit blocking, mid-session mode switching, diff accuracy, and audit logging.

<details>
<summary>Vision notes</summary>

- Dec 21 #6 (View or live takeover at workstation; attributed diff feedback)
- Dec 21 #7 (Agent behavior while Jeff drives: watch / narrate / step away; remembered default & audit signal)
</details>
