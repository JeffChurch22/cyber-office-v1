---
id: "CO-032"
title: "Prove the Full v1 Job Flow End to End"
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

# CO-032: Prove the Full v1 Job Flow End to End

**Owner:** QA Verifier | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-014`, `CO-016`, `CO-030`, `CO-031` | **Unblocks:** `CO-033`, `CO-034`

## What we're building

Build one automated end-to-end test proving the whole Cyber Office v1 loop works together: from a CEO task, through delegation, wall boards, desk takeover, QA failure, blocked Boss override, QA pass, and final merge.

## How it works

Create `tests/e2e/v1_lifecycle_test.go` and Playwright spec `web/tests/e2e/lifecycle.spec.ts`. Run the real `kairon office serve` binary against a temp Git repo and deterministic mock `agy` harness (plus an optional `--live-agy` flag for a manual real-quota smoke test). Verify every SQLite event in order: `ticket.created -> boss.routed -> delegation.down_tier -> screen.staged -> knock.queued -> takeover.started -> takeover.handback_diff -> handoff.submitted -> qa.failed -> boss.override_blocked -> qa.passed -> merge.completed`.

## Done when

- [ ] Suite runs headless with no flaky network calls and finishes in under 90 seconds.
- [ ] Proves Boss cannot override `qa.failed`, while an explicit CEO override works.
- [ ] All three wall boards show final `DONE` state after merge to `main`.
- [ ] Optional `--live-agy` mode documents and passes a tiny 1-ticket live smoke test.

## How to test

Run `go test -tags=e2e -v ./tests/e2e -run TestV1Lifecycle` and `npx playwright test` in `web/`. Save the full event-log trace.

<details>
<summary>Vision notes</summary>

- Open questions: First build slice (prove job lifecycle end to end)
- Dec 20 & Dec 21 full workflow
</details>
