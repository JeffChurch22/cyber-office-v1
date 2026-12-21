---
id: "CO-006"
title: "Subscription Quota Monitor & Gemini 4 Shadow-Pricing Table"
milestone: "M0"
department: "Platform & Harness"
status: "Backlog"
priority: "P1"
fast_lane_class: "Standard"
owner_role: "Staff (Down-Tier)"
agy_model: "gemini-4-hydrogen-medium"
estimate_pts: 3
kairon_action: "extend"
kairon_paths: ["internal/inference/pricing.go"]
depends_on: ["CO-002"]
blocks: ["CO-021"]
---

# CO-006: Subscription Quota Monitor & Gemini 4 Shadow-Pricing Table

**Milestone:** `M0` — Fork Foundation & agy Harness Swap  
**Department:** Platform & Harness  
**Owner Role:** Staff (Down-Tier) | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `extend`

## Summary

Extend Kairon's exact-ID pricing table with Dec 2026 Gemini 4 shadow rates (including cached input and thinking tokens) for objective auditor cost-per-passed-ticket comparisons, and add a live `agy` quota monitor that throttles concurrency before hitting 5-hour plan caps.

## Technical Spec

Extend `Price` in `internal/inference/pricing.go` with `CachedInputUSDPerMTok` and `ThinkingCountsAsOutput` (default `true`). Ship default table entries for `gemini-4-carbon-*` ($4/$20, cached $0.20), `gemini-4-neon-*` ($3/$15, cached $0.15), `gemini-4-hydrogen-*` and `gemini-helium-*` ($1.50/$7.50, cached $0.075), `gemini-3.5-flash-lite` ($0.30/$2.50), and `gemini-2.5-flash-lite` ($0.10/$0.40). Add a quota poller running `agy -p /usage` on demand/interval to expose remaining 5-hour/weekly percentages and pause spawning non-urgent workers below a configurable reserve threshold.

## Kairon Reference Paths

- `internal/inference/pricing.go`

## Vision Doc Traceability

- Dec 21 #3 (Cost per ticket comparison)
- Dec 21 #18 & #19 (Cost per QA-passed ticket metric)

## Dependencies

- **Depends on:** `CO-002`
- **Blocks:** `CO-021`

## Acceptance Criteria

- [ ] `PriceTable.Cost` accurately prices uncached input, 95%-discounted cached input, output, and thinking tokens; unknown models return `Known: false`.
- [ ] Table validation rejects negative, NaN, infinite, or blank model IDs.
- [ ] Quota monitor parses sample `/usage` output and signals `SlotThrottle` when remaining 5-hour quota falls under the configured floor (default 15%).
- [ ] Shadow USD cost logs per invocation even when running on flat-rate Antigravity subscription quota.

## QA Handoff Verification

Run `go test -race ./internal/inference/...` verifying cached-token arithmetic, thinking-token billing, and `/usage` throttle thresholds.
