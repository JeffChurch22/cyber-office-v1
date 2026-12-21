---
id: "VO-034"
title: "Single-Command kairon office up Launcher, Cold-Restart Proof & v1 Runbook"
milestone: "M6"
department: "QA & Launch Gate"
status: "Backlog"
priority: "P1"
fast_lane_class: "Standard"
owner_role: "Boss"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-032", "VO-033"]
blocks: []
---

# VO-034: Single-Command kairon office up Launcher, Cold-Restart Proof & v1 Runbook

**Milestone:** `M6` — Lifecycle Proof, Red-Team & v1 Launch  
**Department:** QA & Launch Gate  
**Owner Role:** Boss | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `net_new`

## Summary

Ship a single-command `kairon office up` launcher that validates local `agy` prerequisites, runs SQLite migrations, serves the built `web/` bundle alongside the daemon, proves zero-loss cold-restart away staging, and documents daily operation in `docs/V1-RUNBOOK.md`.

## Technical Spec

Add `up` subcommand in `cmd/kairon/cmd/office.go` performing preflight checks (`agy --version`, `agy models` slug verification against charters, cached auth status, `git` + `gh` presence, SQLite schema migration), serving embedded/built `web/dist/` on `http://127.0.0.1:4173`, and printing a startup summary without opening broken links. Add cold-restart test (`SIGKILL` daemon mid-state, restart, confirm identical staged snapshot & zero lost events). Write `docs/V1-RUNBOOK.md` covering daily startup, quota hygiene, succession, audits, and v2 personal-space/Quest handoff.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Presence: while Jeff is away (cold-restart staging)
- Scope: personal now, product-shaped later

## Dependencies

- **Depends on:** `VO-032`, `VO-033`
- **Blocks:** None

## Acceptance Criteria

- [ ] `kairon office up --check` validates every charter model slug against `agy models` and exits non-zero with actionable remediation when auth/binary is missing.
- [ ] `kairon office up` serves both API/WS and built `web/dist/` from one local process.
- [ ] `SIGKILL` + restart recovers identical board projections, desk states, knock ledgers, and standup delta with zero lost events.
- [ ] `docs/V1-RUNBOOK.md` covers startup, backup/restore of `.office/`, audit cadence, and how to build Virtual Office v1.1 inside v1.

## QA Handoff Verification

Run `kairon office up --check`, execute cold-restart test `go test -tags=e2e ./tests/e2e -run TestColdRestartStaging`, and verify `docs/V1-RUNBOOK.md` passes link/command checks.
