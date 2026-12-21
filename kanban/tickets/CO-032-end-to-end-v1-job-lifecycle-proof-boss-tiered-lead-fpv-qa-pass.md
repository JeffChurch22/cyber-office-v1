---
id: "CO-032"
title: "End-to-End v1 Job Lifecycle Proof (Boss -> Tiered Lead -> FPV -> QA Pass)"
milestone: "M6"
department: "QA & Launch Gate"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "QA Verifier"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "net_new"
kairon_paths: []
depends_on: ["CO-014", "CO-016", "CO-030", "CO-031"]
blocks: ["CO-033", "CO-034"]
---

# CO-032: End-to-End v1 Job Lifecycle Proof (Boss -> Tiered Lead -> FPV -> QA Pass)

**Milestone:** `M6` — Lifecycle Proof, Red-Team & v1 Launch  
**Department:** QA & Launch Gate  
**Owner Role:** QA Verifier | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `net_new`

## Summary

Build and pass the deterministic end-to-end integration test proving the complete Cyber Office v1 job lifecycle from Jeff's CEO task through tiered delegation, live wall boards, GTA FPV takeover, hand-back diff attribution, clean-worktree QA pass, blocked Boss override, and deterministic merge.

## Technical Spec

Create `tests/e2e/v1_lifecycle_test.go` + Playwright spec `web/tests/e2e/lifecycle.spec.ts` driving the real `kairon office serve` binary against a temporary Git repo and deterministic mock `agy` harness (plus an optional `--live-agy` flag for manual smoke run on real subscription quota). Assert every SQLite event transition: `ticket.created -> boss.routed -> delegation.down_tier -> screen.staged -> knock.queued -> takeover.started -> takeover.handback_diff -> handoff.submitted -> qa.failed -> boss.override_blocked -> qa.passed -> merge.completed`.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Open questions: First build slice (prove job lifecycle end to end)
- Dec 20 & Dec 21 full workflow

## Dependencies

- **Depends on:** `CO-014`, `CO-016`, `CO-030`, `CO-031`
- **Blocks:** `CO-033`, `CO-034`

## Acceptance Criteria

- [ ] Automated E2E suite runs headless in CI/local shell with zero external network flakiness and finishes in <90s.
- [ ] Proves Boss cannot override `qa.failed` while CEO override path works when explicitly invoked.
- [ ] Verifies all three wall boards match final `DONE` state after deterministic merge to `main`.
- [ ] Optional `--live-agy` mode documents and passes a minimal 1-ticket smoke test against real `agy` credentials.

## QA Handoff Verification

Run `go test -tags=e2e -v ./tests/e2e -run TestV1Lifecycle` and `npx playwright test` in `web/` attaching full event-log trace output.
