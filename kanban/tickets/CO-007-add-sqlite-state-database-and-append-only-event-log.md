---
id: "CO-007"
title: "Add SQLite State Database and Append-Only Event Log"
milestone: "M1"
department: "Governance & State"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Architect"
agy_model: "gemini-4-carbon-high"
estimate_pts: 5
kairon_action: "net_new"
kairon_paths: []
depends_on: ["CO-001"]
blocks: ["CO-008", "CO-011", "CO-017", "CO-018", "CO-019"]
---

# CO-007: Add SQLite State Database and Append-Only Event Log

**Owner:** Architect | **Model:** `gemini-4-carbon-high` | **Size:** 5 pts  
**Depends on:** `CO-001` | **Unblocks:** `CO-008`, `CO-011`, `CO-017`, `CO-018`, `CO-019`

## What we're building

Create the single SQLite database that stores every seat, ticket, board card, knock, handoff, audit, and succession record. Every change also appends a log row so the 3D office only reflects real saved state.

## How it works

Create `internal/store/` using `modernc.org/sqlite` (pure Go, no CGO compiler needed). Run versioned embedded SQL migrations in `WAL` mode (safe for one writer and many readers at once) with foreign keys on and a busy timeout. Tables: `seats`, `tickets`, `board_cards`, `events` (increasing sequence number + JSON payload + actor + timestamp), `knocks`, `knock_ledgers`, `handoffs`, `qa_verdicts`, `ceo_overrides`, `audits`, `successions`, and `ceo_state` (`door_open`, `last_presence_at`). Every repository write inserts an `events` row inside the same SQL transaction.

## Done when

- [ ] Migrations run safely more than once on a fresh `.office/office.db` with no CGO.
- [ ] Every ticket, knock, handoff, QA verdict, and succession change writes an immutable `events` row in the same transaction.
- [ ] Concurrent read/write stress test passes under `-race` with zero `SQLITE_BUSY` errors.
- [ ] `EventsSince(seqOrTimestamp)` returns ordered updates for away-staging and WebSocket catch-up.

## How to test

Run `go test -race ./internal/store/...`. Confirm repeatable migrations, rollback on failure, and safe concurrent writes.

<details>
<summary>Vision notes</summary>

- Presence: while Jeff is away (event log as single source of truth)
- Dec 21 #11 (One underlying work state for all boards)
- Dec 21 #12 (Async by default; event-driven staging)
</details>
