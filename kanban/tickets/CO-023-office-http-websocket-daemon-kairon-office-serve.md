---
id: "CO-023"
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
depends_on: ["CO-004", "CO-017", "CO-018", "CO-019"]
blocks: ["CO-024", "CO-025", "CO-026"]
---

# CO-023: Office HTTP + WebSocket Daemon (kairon office serve)

**Milestone:** `M4` — Local Office Daemon & FPV Takeover API  
**Department:** Daemon & Takeover API  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `extend`

## Summary

Add a local loopback HTTP + WebSocket server (`kairon office serve`) exposing all three board projections, seat telemetry, live `agy` `step_update` streams, staged scene snapshots, knock queue actions, CEO door toggle, and direct CEO-to-seat tasking logged into Boss awareness. Also exposes a lightweight Hermes3D `custom` HTTP runtime adapter so an unmodified `iamlukethedev/Hermes3D` frontend can visually inspect live `agy` agents immediately after M4.

## Technical Spec

Create `internal/server/daemon.go`, `routes.go`, `ws.go`, and wire CLI subcommand `cmd/kairon/cmd/office.go`. Bind strictly to `127.0.0.1` by default (optional local token auth). REST endpoints: `/api/state/snapshot`, `/api/boards/{rollup,company,department/:name}`, `/api/tickets`, `/api/knocks` (`POST wave-in|bounce|mark-invalid`), `/api/ceo/door`, `/api/standup`, `/api/audits`, `/api/successions`, `/api/seats/:id/task` (automatically logs `ceo.direct_task` into Boss awareness feed). WebSocket `/ws/office` broadcasts typed incremental events (`event.seq` cursor for reconnect catch-up). Add a thin Hermes3D `custom` runtime adapter (`internal/server/hermes3d.go`) exposing `GET /health`, `GET /state`, `GET /registry`, `POST /v1/chat/completions`, plus `agents.message` / `agents.handoff` bridging backed strictly by Cyber Office's SQLite event store and `agy` runtime (no Next.js server or `~/.hermes` state).

## Kairon Reference Paths

- `cmd/kairon`
- `internal/agent/manager.go`
- `internal/watcher`

## Vision Doc Traceability

- Dec 20 (PC screen first, live office state)
- Dec 21 #8 (CEO office open/closed door; direct tasking logged to Boss)
- Dec 21 #9 & #11 (Live boards & knock queue)
- Dec 23 (Hybrid Hermes3D MIT visual adapter; Go daemon stays source of truth)

## Dependencies

- **Depends on:** `CO-004`, `CO-017`, `CO-018`, `CO-019`
- **Blocks:** `CO-024`, `CO-025`, `CO-026`

## Acceptance Criteria

- [ ] Server binds to loopback only by default and rejects cross-origin writes outside configured local shell origins.
- [ ] WebSocket reconnect with `?since_seq=N` replays missed events deterministically with zero duplicates.
- [ ] Direct CEO tasking to Backend Lead logs a visible `ceo.direct_task` notification in Boss awareness state.
- [ ] Graceful SIGINT/SIGTERM shuts down HTTP/WS listeners and persists active seat states cleanly.
- [ ] Hermes3D `custom` runtime adapter endpoints (`GET /health`, `GET /state`, `GET /registry`, `POST /v1/chat/completions`, `agents.message`/`agents.handoff`) return live seat/state projections from the SQLite event store with the Go daemon as the sole source of truth.

## QA Handoff Verification

Run `go test -race ./internal/server/...` covering REST contracts, WS sequence catch-up, Boss awareness logging on direct tasking, localhost origin checks, and Hermes3D `custom` runtime adapter routes.
