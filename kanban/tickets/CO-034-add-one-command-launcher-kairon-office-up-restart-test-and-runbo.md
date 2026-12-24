---
id: "CO-034"
title: "Add One-Command Launcher (kairon office up), Restart Test, and Runbook"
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
depends_on: ["CO-032", "CO-033"]
blocks: []
---

# CO-034: Add One-Command Launcher (kairon office up), Restart Test, and Runbook

**Owner:** Boss | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-032`, `CO-033` | **Unblocks:** None

## What we're building

Ship one command (`kairon office up`) that checks prerequisites, migrates SQLite, and serves the web UI and daemon together. Prove a hard crash loses zero events, and write a simple daily runbook.

## How it works

Add `up` subcommand in `cmd/kairon/cmd/office.go`. Run preflight checks (`agy --version`, `agy models` vs. charters, cached auth status, `git` + `gh` check, SQLite migrations), serve built `web/dist/` on `http://127.0.0.1:4173`, and print a clean startup summary (no dead links). Add a cold-restart test (`SIGKILL` mid-state, restart, confirm identical snapshot and zero lost events). Write `docs/V1-RUNBOOK.md` covering daily startup, `.office/` backups, quota hygiene, succession, audits, and v2 handoff.

## Done when

- [ ] `kairon office up --check` checks every charter model slug against `agy models` and exits non-zero with clear fix steps when anything is missing.
- [ ] `kairon office up` serves both API/WS and built `web/dist/` from one local process.
- [ ] `SIGKILL` plus restart restores identical boards, desks, knock ledgers, and standup delta with zero lost events.
- [ ] `docs/V1-RUNBOOK.md` covers startup, `.office/` backup/restore, audit schedule, and building v1.1 inside v1.

## How to test

Run `kairon office up --check`, `go test -tags=e2e ./tests/e2e -run TestColdRestartStaging`, and verify all links/commands in `docs/V1-RUNBOOK.md`.

<details>
<summary>Vision notes</summary>

- Presence: while Jeff is away (cold-restart staging)
- Scope: personal now, product-shaped later
</details>
