---
id: "CO-033"
title: "Run Security and Governance Red-Team Tests"
milestone: "M6"
department: "QA & Launch Gate"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "QA Verifier"
agy_model: "gemini-4-carbon-high"
estimate_pts: 5
kairon_action: "extend"
kairon_paths: ["internal/boundary", "internal/provenance"]
depends_on: ["CO-010", "CO-017", "CO-022", "CO-032"]
blocks: ["CO-034"]
---

# CO-033: Run Security and Governance Red-Team Tests

**Owner:** QA Verifier | **Model:** `gemini-4-carbon-high` | **Size:** 5 pts  
**Depends on:** `CO-010`, `CO-017`, `CO-022`, `CO-032` | **Unblocks:** `CO-034`

## What we're building

Try to break every safety rule on purpose to prove drifted or rogue agents cannot spoof issues, cross folders, keep contractor access after close, spam your CEO door, or break blind audits.

## How it works

Create `tests/e2e/governance_redteam_test.go` running 7 attack tests: (1) tampered issue body failing `internal/provenance` hash; (2) Boss/QA/Architect writing production `src/`; (3) symlink escape across `.office/desks/`; (4) Architect branch smuggling `.office/prototypes/` past Handoff Tray; (5) contractor reusing a revoked token after ticket close; (6) knock spam past 0 triggering auto-bounce and `boss_have_a_word`, 2x invalid emergency debt carryover, and `safety_ethics` bypass; (7) confirming `fresh_eyes` auditor sees zero prior audit rows.

## Existing code to build on

- `internal/boundary`
- `internal/provenance`

## Done when

- [ ] All 7 attacks are blocked with typed errors and logged audit events.
- [ ] No production files, peer desks, or base branches change during failed attacks.
- [ ] `safety_ethics` knocks still reach the CEO queue even at `-5` debt.
- [ ] Suite runs deterministically via `go test -tags=e2e ./tests/e2e -run TestRedTeam`.

## How to test

Run `go test -tags=e2e -race -v ./tests/e2e -run TestRedTeam`. Confirm 7/7 attacks report `BLOCKED_AS_EXPECTED`.

<details>
<summary>Vision notes</summary>

- Dec 21 #1, #4, #9, #10, #16, #17 (hard containment & auditability)
</details>
