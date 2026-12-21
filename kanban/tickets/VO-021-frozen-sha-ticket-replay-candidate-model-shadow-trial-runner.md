---
id: "VO-021"
title: "Frozen-SHA Ticket Replay & Candidate Model Shadow-Trial Runner"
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
depends_on: ["VO-006", "VO-009", "VO-014"]
blocks: ["VO-022"]
---

# VO-021: Frozen-SHA Ticket Replay & Candidate Model Shadow-Trial Runner

**Milestone:** `M3` — Multi-Board Engine, Staging & Two-Person Audit Firm  
**Department:** Charters & Audit Firm  
**Owner Role:** QA Verifier | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `extend`

## Summary

Snapshot every completed ticket's starting Git SHA, spec version, verified input, and QA checks so the audit firm can replay past tickets against candidate `agy` replacement models in isolated worktrees and compare quality, speed, and cost per QA-passed ticket.

## Technical Spec

Create `internal/eval/shadow.go` extending `candidate.go` and `runner.go`. Add `ticket_snapshots` capture at ticket start (`base_git_sha`, `spec_version`, `input_yaml_path`, `qa_checks_yaml`, actual `shadow_usd`, `qa_bounces`, `duration_ms`). `RunShadowTrial(snapshotID, candidateModels[])` checks out `base_git_sha` into disposable worktrees, runs each candidate `agy --model <slug>` with identical checks, runs `internal/checks` + QA verifier, and outputs a comparative scorecard (`pass_rate`, `median_latency`, `cost_per_passed_ticket`).

## Kairon Reference Paths

- `internal/eval/candidate.go`
- `internal/eval/runner.go`

## Vision Doc Traceability

- Dec 21 #3 (Shadow-trial comparison against feasible replacement models)
- Dec 21 #19 (Cost per QA-passed ticket metric)

## Dependencies

- **Depends on:** `VO-006`, `VO-009`, `VO-014`
- **Blocks:** `VO-022`

## Acceptance Criteria

- [ ] Every completed ticket automatically freezes its replay snapshot with zero manual curation.
- [ ] Shadow trials run strictly in detached disposable worktrees and never mutate live branches or permanent desks.
- [ ] Scorecard computes `cost_per_qa_passed_ticket = total_shadow_usd / passed_count` (handling zero passes as `∞/FAILED`).
- [ ] Supports `--dry-run` stub replay verifying identical check harness execution across 2+ candidate models.

## QA Handoff Verification

Run `go test -race ./internal/eval/... -run TestShadow` against a stub multi-model fixture comparing 2 candidates.
