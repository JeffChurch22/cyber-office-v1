---
id: "VO-017"
title: "CEO Knock Gate, Budget/Debt Ledger & 'Boss Has a Word' Workflow"
milestone: "M2"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "net_new"
kairon_paths: []
depends_on: ["VO-007", "VO-013"]
blocks: ["VO-023", "VO-031", "VO-033"]
---

# VO-017: CEO Knock Gate, Budget/Debt Ledger & 'Boss Has a Word' Workflow

**Milestone:** `M2` — Role Charters, Tiered Delegation & Governance Gates  
**Department:** Charters & Audit Firm  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `net_new`

## Summary

Implement the deterministic escalation gate between agents and Jeff's CEO desk so routine noise stays with the Boss, legitimate emergencies bypass freely, invalid emergencies carry 2x persistent debt, `safety_ethics` never locks out, and repeated bounces trigger a formal 'Boss has a word' coaching ticket.

## Technical Spec

Create `internal/governance/knocks.go` backed by `knocks` and `knock_ledgers` in SQLite. Categories: `normal` (costs 1 knock), `boss_is_problem`, `blocked_on_ceo`, `big_idea` (free upfront), `safety_ethics` (free upfront AND never blocked even at negative balance/debt). `PostDeemInvalid(knockID, actor)` charges 2 knocks, carrying negative balance forward as persistent cross-cycle `debt`. Time-drip replenishment adds budget on elapsed wall clock (never per-project reset). Earn-back refunds 1 knock when Jeff waves in and acts on a normal knock. When `bounced_attempts >= threshold` (default 3 in 24h), emit `governance.boss_have_a_word` task assigned to Boss and visible to Auditors.

## Kairon Reference Paths

- *(net new — no upstream Kairon file modified)*

## Vision Doc Traceability

- Dec 21 #9 (Escalation gate: knocks, hard rules, knock budget, debt)
- Dec 21 #10 (Over-budget pattern: the boss has a word)

## Dependencies

- **Depends on:** `VO-007`, `VO-013`
- **Blocks:** `VO-023`, `VO-031`, `VO-033`

## Acceptance Criteria

- [ ] Over-budget `normal` knock auto-bounces to Boss with note without entering Jeff's queue.
- [ ] `safety_ethics` knock reaches Jeff's queue even when agent balance is `-4` in debt.
- [ ] Post-deemed invalid emergency knock deducts `2`, persists debt across cycle drip, and logs auditor event.
- [ ] Hitting bounce threshold automatically creates a `boss_have_a_word` conversation record routed to Boss.

## QA Handoff Verification

Run `go test -race ./internal/governance/... -run TestKnock` covering all 5 categories, 2x debt rollover, drip + earn-back math, safety bypass, and Boss-has-a-word trigger.
