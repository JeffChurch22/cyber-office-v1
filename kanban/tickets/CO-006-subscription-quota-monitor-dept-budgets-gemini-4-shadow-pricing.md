---
id: "CO-006"
title: "Subscription Quota Monitor, Dept Budgets & Gemini 4 Shadow Pricing"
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

# CO-006: Subscription Quota Monitor, Dept Budgets & Gemini 4 Shadow Pricing

**Milestone:** `M0` — Fork Foundation & agy Harness Swap  
**Department:** Platform & Harness  
**Owner Role:** Staff (Down-Tier) | **Model:** `gemini-4-hydrogen-medium` | **Estimate:** 3 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Standard`  
**Kairon Basis:** `extend`

## Summary

Extend Kairon's exact-ID pricing table with Dec 2026 Gemini 4 shadow rates (including cached input and thinking tokens) for objective auditor cost-per-passed-ticket comparisons, and add a calibrated `agy usage --json` quota monitor with a 3-layer department budget ledger (office reserve floor, per-department slices, per-ticket caps), runway-vs-reset ETA, and soft down-tier/drain/park brakes.

## Technical Spec

Extend `Price` in `internal/inference/pricing.go` with `CachedInputUSDPerMTok` and `ThinkingCountsAsOutput` (default `true`). Ship default table entries for `gemini-4-carbon-*` ($4/$20, cached $0.20), `gemini-4-neon-*` ($3/$15, cached $0.15), `gemini-4-hydrogen-*` and `gemini-helium-*` ($1.50/$7.50, cached $0.075), `gemini-3.5-flash-lite` ($0.30/$2.50), and `gemini-2.5-flash-lite` ($0.10/$0.40). Add a quota poller running `agy usage --json` (equivalent to `agy -p "/usage"`) on demand/interval to expose remaining 5-hour and weekly percentages plus reset timestamps. Calibrate weighted token burn (exact `agy` `usage` JSON multiplied by shadow rates) against observed `%` drops to compute live burn rate and time-to-empty vs. time-to-reset. Enforce a 3-layer budget ledger: (1) global reserve floor (default 10% of 5h / 10% of weekly), (2) configurable per-department `%` slices of the usable pool with a protected QA share (default Heavy Build / Lean QA: Backend 35%, Frontend 30%, QA 15%, Charters/Audit 10%, Boss 10%), and (3) per-ticket/seat shadow-cost caps. Apply graduated brakes per department slice: `70%` down-tier routine work (`Neon -> Hydrogen -> Helium`) and cut concurrency by 1; `90%` drain in-flight only; `100%` park new starts until reset or an approved cross-department budget-borrow knock. Keep autonomous AI credit overages off by default.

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
- [ ] Quota monitor parses sample `agy usage --json` output for 5-hour/weekly `%` and reset times, and calibrates weighted token burn into live runway ETA (empty-in vs. reset-in).
- [ ] 3-layer budget ledger enforces the global reserve floor (default 10% 5h / 10% weekly), per-department `%` slices with protected QA allocation, and per-ticket caps.
- [ ] Graduated department brakes trigger down-tier at 70%, drain-only at 90%, and park-or-borrow-knock at 100%; autonomous AI credit overages default to disabled.
- [ ] Shadow USD/unit cost logs per invocation, seat, ticket, and department even when running on flat-rate Antigravity subscription quota.

## QA Handoff Verification

Run `go test -race ./internal/inference/...` verifying cached-token arithmetic, thinking-token billing, `agy usage --json` parsing, burn-rate runway calibration, reserve-floor protection, and 70%/90%/100% department brake transitions.
