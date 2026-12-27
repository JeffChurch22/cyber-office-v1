---
id: "CO-009"
title: "Build Git Handoff Tray and QA-Gated Merge Service"
milestone: "M1"
department: "Governance & State"
status: "Ready"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-medium"
estimate_pts: 5
kairon_action: "extend"
kairon_paths: [".kairon/scripts/worktree-create.sh", ".kairon/scripts/worktree-merge.sh", "cmd/kairon/templates/kairon/scripts/worktree-create.sh", "cmd/kairon/templates/kairon/scripts/worktree-merge.sh"]
depends_on: ["CO-008"]
blocks: ["CO-014", "CO-015", "CO-018", "CO-021"]
---

# CO-009: Build Git Handoff Tray and QA-Gated Merge Service

**Owner:** Backend Lead | **Model:** `gemini-4-neon-medium` | **Size:** 5 pts  
**Depends on:** `CO-008` | **Unblocks:** `CO-014`, `CO-015`, `CO-018`, `CO-021`

## What we're building

Make code handoffs safe and tamper-proof using Git worktrees (extra checkouts of the same repo). Builders submit a clean branch and `handoff.yaml`, QA tests that exact commit, and merging only works after QA passes or the CEO logs an override.

## How it works

Create `internal/handoff/` wrapping Kairon's `worktree-create.sh` and `worktree-merge.sh`. `Submit()` checks for a clean working tree, confirms it builds on `base_git_sha`, writes `handoff.yaml` (`ticket_id`, `base_git_sha`, `head_sha`, `spec_version`, `qa_check_cmd`, `staged_artifact_or_url`, `diff_stat`) to `.office/handoff/<ticket>/`, and adds a `handoffs` row. `PrepareQAWorktree(handoffID)` checks out that exact `head_sha` (detached) in a fresh worktree. `MergeIfApproved(ticketID)` refuses to merge to `base_branch` unless `qa_verdicts` shows `PASS` for that exact `head_sha` (or `ceo_overrides` logs an override for that `head_sha`).

## Existing code to build on

- `.kairon/scripts/worktree-create.sh`
- `.kairon/scripts/worktree-merge.sh`
- `cmd/kairon/templates/kairon/scripts/worktree-create.sh`
- `cmd/kairon/templates/kairon/scripts/worktree-merge.sh`

## Done when

- [ ] Dirty working trees or missing `handoff.yaml` fields fail `Submit()` before touching the Handoff Tray.
- [ ] `MergeIfApproved` rejects branches with no verdict, a `FAIL`, or a `PASS` from an older `head_sha`.
- [ ] A CEO override only works when `actor == "ceo"` and logs the reason and `head_sha`.
- [ ] Leftover worktrees from crashed processes clean up safely without deleting `handoff.yaml` history.

## How to test

Run `go test -race ./internal/handoff/...` against a temp local bare Git repo. Confirm stale-SHA rejection, QA `PASS` merge, and CEO override logging.

<details>
<summary>Vision notes</summary>

- Dec 21 #1 (Handoff tray)
- Dec 21 #16 (QA defines done; no LLM holds merge button)
</details>
