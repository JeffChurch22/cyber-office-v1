---
id: "CO-023"
title: "Build Local Office Server and WebSocket Daemon (kairon office serve)"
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

# CO-023: Build Local Office Server and WebSocket Daemon (kairon office serve)

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-004`, `CO-017`, `CO-018`, `CO-019` | **Unblocks:** `CO-024`, `CO-025`, `CO-026`

## What we're building

Run a local HTTP and WebSocket server (`kairon office serve`) that feeds live boards, seat status, `agy` progress, knocks, CEO door state, and direct tasking to the browser UI. Also include a thin Hermes3D `custom` adapter so stock `iamlukethedev/Hermes3D` can connect early after M4.

## How it works

Create `internal/server/daemon.go`, `routes.go`, `ws.go`, and wire `cmd/kairon/cmd/office.go`. Bind to `127.0.0.1` only by default (optional local token auth). REST routes: `/api/state/snapshot`, `/api/boards/{rollup,company,department/:name}`, `/api/tickets`, `/api/knocks` (`POST wave-in|bounce|mark-invalid`), `/api/ceo/door`, `/api/standup`, `/api/audits`, `/api/successions`, and `/api/seats/:id/task` (logs `ceo.direct_task` to Boss awareness for direct tasking). WebSocket `/ws/office` streams numbered updates (`event.seq`) so reconnects catch up cleanly. Add `internal/server/hermes3d.go` for the Hermes3D `custom` runtime adapter (`GET /health`, `GET /state`, `GET /registry`, `POST /v1/chat/completions`, plus `agents.message`/`agents.handoff`), reading strictly from Cyber Office's SQLite store and `agy` runtime (no Next.js server or `~/.hermes` state).

## Existing code to build on

- `cmd/kairon`
- `internal/agent/manager.go`
- `internal/watcher`

## Done when

- [ ] Server binds to loopback (`127.0.0.1`) only by default and blocks writes from unknown origins.
- [ ] Reconnecting `/ws/office?since_seq=N` replays missed events in order with no duplicates.
- [ ] Direct tasking from CEO to Backend Lead posts a `ceo.direct_task` notice in Boss awareness state.
- [ ] SIGINT/SIGTERM stops HTTP/WS cleanly and saves active seat states.
- [ ] Hermes3D `custom` adapter routes (`GET /health`, `GET /state`, `GET /registry`, `POST /v1/chat/completions`, `agents.message`/`agents.handoff`) serve live SQLite seat/state data with the Go daemon as the single source of truth.

## How to test

Run `go test -race ./internal/server/...`. Confirm REST routes, WS catch-up, Boss awareness logging, origin checks, and Hermes3D adapter routes pass.

<details>
<summary>Vision notes</summary>

- Dec 20 (PC screen first, live office state)
- Dec 21 #8 (CEO office open/closed door; direct tasking logged to Boss)
- Dec 21 #9 & #11 (Live boards & knock queue)
- Dec 23 (Hybrid Hermes3D MIT visual adapter; Go daemon stays source of truth)
</details>
