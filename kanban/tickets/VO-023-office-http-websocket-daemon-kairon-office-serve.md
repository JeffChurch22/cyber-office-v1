---
id: "VO-023"
title: "Office HTTP + WebSocket Daemon (kairon office serve)"
milestone: "M4"
department: "Daemon & Takeover API"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "extend"
kairon_paths: ["cmd/kairon", "internal/agent/manager.go", "internal/watcher"]
depends_on: ["VO-004", "VO-017", "VO-018", "VO-019"]
blocks: ["VO-024", "VO-025", "VO-026"]
---

# VO-023: Office HTTP + WebSocket Daemon (kairon office serve)

**Milestone:** `M4` — Local Office Daemon & FPV Takeover API  
**Department:** Daemon & Takeover API  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `extend`

## Summary

Add a local loopback HTTP + WebSocket server (`kairon office serve`) exposing all three board projections, seat telemetry, live `agy` `step_update` streams, staged scene snapshots, knock queue actions, CEO door toggle, and direct CEO-to-seat tasking logged into Boss awareness.

## Technical Spec

Create `internal/server/daemon.go`, `routes.go`, `ws.go`, and wire CLI subcommand `cmd/kairon/cmd/office.go`. Bind strictly to `127.0.0.1` by default (optional local token auth). REST endpoints: `/api/state/snapshot`, `/api/boards/{rollup,company,department/:name}`, `/api/tickets`, `/api/knocks` (`POST wave-in|bounce|mark-invalid`), `/api/ceo/door`, `/api/standup`, `/api/audits`, `/api/successions`, `/api/seats/:id/task` (automatically logs `ceo.direct_task` into Boss awareness feed). WebSocket `/ws/office` broadcasts typed incremental events (`event.seq` cursor for reconnect catch-up).

## Kairon Reference Paths

- `cmd/kairon`
- `internal/agent/manager.go`
- `internal/watcher`

## Vision Doc Traceability

- Dec 20 (PC screen first, live office state)
- Dec 21 #8 (CEO office open/closed door; direct tasking logged to Boss)
- Dec 21 #9 & #11 (Live boards & knock queue)

## Dependencies

- **Depends on:** `VO-004`, `VO-017`, `VO-018`, `VO-019`
- **Blocks:** `VO-024`, `VO-025`, `VO-026`

## Acceptance Criteria

- [ ] Server binds to loopback only by default and rejects cross-origin writes outside configured local shell origins.
- [ ] WebSocket reconnect with `?since_seq=N` replays missed events deterministically with zero duplicates.
- [ ] Direct CEO tasking to Backend Lead logs a visible `ceo.direct_task` notification in Boss awareness state.
- [ ] Graceful SIGINT/SIGTERM shuts down HTTP/WS listeners and persists active seat states cleanly.

## QA Handoff Verification

Run `go test -race ./internal/server/...` covering REST contracts, WS sequence catch-up, Boss awareness logging on direct tasking, and localhost origin checks.
