---
id: "CO-021"
title: "Replay Finished Tickets to Shadow-Test New Models"
milestone: "M3"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P1"
fast_lane_class: "Architectural"
owner_role: "QA Verifier"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "extend"
kairon_paths: ["internal/eval/candidate.go", "internal/eval/runner.go"]
depends_on: ["CO-006", "CO-009", "CO-014"]
blocks: ["CO-022"]
---

# CO-021: Replay Finished Tickets to Shadow-Test New Models

**Owner:** QA Verifier | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-006`, `CO-009`, `CO-014` | **Unblocks:** `CO-022`

## What we're building

Save a frozen snapshot of every finished ticket so the audit firm can replay it with new `agy` models in throwaway worktrees. Compare pass rate, speed, and cost per QA-passed ticket before switching anyone's model.

## How it works

Create `internal/eval/shadow.go` extending `candidate.go` and `runner.go`. Record `ticket_snapshots` at ticket start (`base_git_sha`, `spec_version`, `input_yaml_path`, `qa_checks_yaml`, actual `shadow_usd`, `qa_bounces`, `duration_ms`). `RunShadowTrial(snapshotID, candidateModels[])` checks out `base_git_sha` in disposable worktrees, runs each `agy --model <slug>` against the exact same `internal/checks` and QA verifier, and returns a scorecard (`pass_rate`, `median_latency`, `cost_per_passed_ticket`).

## Existing code to build on

- `internal/eval/candidate.go`
- `internal/eval/runner.go`

## Done when

- [ ] Every finished ticket saves its replay snapshot automatically.
- [ ] Shadow trials run in disposable detached worktrees and never touch live branches or personal desks.
- [ ] Scorecard computes `cost_per_qa_passed_ticket = total_shadow_usd / passed_count` (showing `∞/FAILED` when `passed_count == 0`).
- [ ] `--dry-run` stub replay runs the same check harness across 2 or more candidate models.

## How to test

Run `go test -race ./internal/eval/... -run TestShadow` with a stub 2-model fixture. Confirm identical checks and scorecard math.

<details>
<summary>Vision notes</summary>

- Dec 21 #3 (Shadow-trial comparison against feasible replacement models)
- Dec 21 #19 (Cost per QA-passed ticket metric)
</details>
