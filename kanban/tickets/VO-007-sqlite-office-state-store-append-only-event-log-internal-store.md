---
id: "VO-007"
title: "SQLite Office State Store & Append-Only Event Log (internal/store/)"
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
depends_on: ["VO-001"]
blocks: ["VO-008", "VO-011", "VO-017", "VO-018", "VO-019"]
---

# VO-007: SQLite Office State Store & Append-Only Event Log (internal/store/)

**Milestone:** `M1` — Office State Spine & Three-Way Territory  
**Department:** Governance & State  
**Owner Role:** Architect | **Model:** `gemini-4-carbon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `net_new`

## Summary

Build the transactional SQLite state spine (`modernc.org/sqlite`, pure Go with no CGO) and append-only event log backing every seat, ticket, board card, knock, handoff, audit, and succession record so the 3D office is strictly a view over real state.

## Technical Spec

Create `internal/store/` with versioned embedded SQL migrations (`WAL` mode, foreign keys enabled, busy timeout). Core tables: `seats`, `tickets`, `board_cards`, `events` (monotone sequence + JSON payload + actor + timestamp), `knocks`, `knock_ledgers`, `handoffs`, `qa_verdicts`, `ceo_overrides`, `audits`, `successions`, `ceo_state` (`door_open`, `last_presence_at`). Provide typed repository methods emitting an `events` row atomically inside the same SQL transaction as every state mutation.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Presence: while Jeff is away (event log as single source of truth)
- Dec 21 #11 (One underlying work state for all boards)
- Dec 21 #12 (Async by default; event-driven staging)

## Dependencies

- **Depends on:** `VO-001`
- **Blocks:** `VO-008`, `VO-011`, `VO-017`, `VO-018`, `VO-019`

## Acceptance Criteria

- [ ] Migrations apply idempotently on a fresh `.office/office.db` without CGO dependencies.
- [ ] Every ticket, knock, handoff, QA verdict, and succession write appends an immutable `events` row in the same transaction.
- [ ] Concurrent read/write stress test passes under `-race` with zero `SQLITE_BUSY` failures.
- [ ] `EventsSince(seqOrTimestamp)` returns ordered diffs suitable for away-staging and WebSocket replay.

## QA Handoff Verification

Run `go test -race ./internal/store/...` including migration idempotency, transactional rollback checks, and concurrent writer stress test.
