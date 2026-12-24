---
id: "CO-017"
title: "Add CEO Knock Gate, Debt Ledger, and 'Boss Has a Word'"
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
depends_on: ["CO-007", "CO-013"]
blocks: ["CO-023", "CO-031", "CO-033"]
---

# CO-017: Add CEO Knock Gate, Debt Ledger, and 'Boss Has a Word'

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-007`, `CO-013` | **Unblocks:** `CO-023`, `CO-031`, `CO-033`

## What we're building

Keep routine noise away from your CEO desk while letting real emergencies straight through. Track a knock budget per agent, charge 2x debt for fake emergencies, never block safety issues, and trigger a coaching chat after repeat bounces.

## How it works

Create `internal/governance/knocks.go` using `knocks` and `knock_ledgers` in SQLite. Categories: `normal` (costs 1 knock), `boss_is_problem`, `blocked_on_ceo`, `big_idea` (free upfront), and `safety_ethics` (free upfront AND never blocked even with negative debt). `PostDeemInvalid(knockID, actor)` charges 2 knocks for a false emergency and carries negative balance forward as `debt`. Replenish budget slowly over wall-clock time (never reset per project), and refund 1 knock when you wave in and act on a `normal` knock. When `bounced_attempts >= threshold` (default 3 in 24h), create a `governance.boss_have_a_word` ('Boss has a word') task (`boss_have_a_word`) for Boss that Auditors can see.

## Done when

- [ ] Over-budget `normal` knocks auto-bounce to Boss with a note and stay out of your queue.
- [ ] `safety_ethics` knocks still reach your queue even when balance is `-4`.
- [ ] Marking an emergency invalid deducts `2`, carries debt across refill cycles, and logs an auditor event.
- [ ] Hitting the bounce limit automatically creates a `boss_have_a_word` coaching record for Boss.

## How to test

Run `go test -race ./internal/governance/... -run TestKnock`. Confirm all 5 categories, 2x debt carryover, refill/refund math, safety bypass, and coaching trigger.

<details>
<summary>Vision notes</summary>

- Dec 21 #9 (Escalation gate: knocks, hard rules, knock budget, debt)
- Dec 21 #10 (Over-budget pattern: the boss has a word)
</details>
