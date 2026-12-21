---
id: "CO-009"
title: "Git Worktree Handoff Tray & Deterministic QA-Gated Merge Service"
milestone: "M1"
department: "Governance & State"
status: "Backlog"
priority: "P0"
fast_lane_class: "Standard"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-medium"
estimate_pts: 5
kairon_action: "extend"
kairon_paths: [".kairon/scripts/worktree-create.sh", ".kairon/scripts/worktree-merge.sh", "cmd/kairon/templates/kairon/scripts/worktree-create.sh", "cmd/kairon/templates/kairon/scripts/worktree-merge.sh"]
depends_on: ["CO-008"]
blocks: ["CO-014", "CO-018", "CO-021"]
---

# CO-009: Git Worktree Handoff Tray & Deterministic QA-Gated Merge Service

**Milestone:** `M1` — Office State Spine & Three-Way Territory  
**Department:** Governance & State  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-medium` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `extend`

## Summary

Turn the Handoff Tray into an immutable Git-backed artifact: builders submit a rebased ticket branch plus `handoff.yaml`, QA verifies that exact SHA in a fresh worktree, and a deterministic Go merge service merges to `base_branch` only when SQLite records a QA `PASS` (or logged CEO override).

## Technical Spec

Create `internal/handoff/` wrapping Kairon's `worktree-create.sh` and `worktree-merge.sh`. `Submit()` verifies clean working tree, rebases/checks ancestry against `base_git_sha`, writes `handoff.yaml` (`ticket_id`, `base_git_sha`, `head_sha`, `spec_version`, `qa_check_cmd`, `staged_artifact_or_url`, `diff_stat`) to `.office/handoff/<ticket>/`, and inserts a `handoffs` row. `PrepareQAWorktree(handoffID)` checks out `head_sha` detached in a fresh worktree. `MergeIfApproved(ticketID)` refuses to merge unless `qa_verdicts` shows `PASS` matching the exact `head_sha` (or `ceo_overrides` references that `head_sha`).

## Kairon Reference Paths

- `.kairon/scripts/worktree-create.sh`
- `.kairon/scripts/worktree-merge.sh`
- `cmd/kairon/templates/kairon/scripts/worktree-create.sh`
- `cmd/kairon/templates/kairon/scripts/worktree-merge.sh`

## Vision Doc Traceability

- Dec 21 #1 (Handoff tray)
- Dec 21 #16 (QA defines done; no LLM holds merge button)

## Dependencies

- **Depends on:** `CO-008`
- **Blocks:** `CO-014`, `CO-018`, `CO-021`

## Acceptance Criteria

- [ ] Dirty worktrees or missing `handoff.yaml` fields fail `Submit()` before touching the Handoff Tray.
- [ ] `MergeIfApproved` rejects branches with no verdict, `FAIL` verdict, or a `PASS` tied to an older `head_sha`.
- [ ] Logged CEO override allows merge only when `actor == "ceo"` and records reason + `head_sha` on the card event log.
- [ ] Orphaned crashed-PID worktrees are cleaned up safely while keeping `handoff.yaml` history.

## QA Handoff Verification

Run `go test -race ./internal/handoff/...` against a temporary local bare Git remote verifying stale-SHA rejection, QA `PASS` merge, and CEO override audit trail.
