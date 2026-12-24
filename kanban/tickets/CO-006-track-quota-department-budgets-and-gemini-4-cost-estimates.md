---
id: "CO-006"
title: "Track Quota, Department Budgets, and Gemini 4 Cost Estimates"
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

# CO-006: Track Quota, Department Budgets, and Gemini 4 Cost Estimates

**Owner:** Staff (Down-Tier) | **Model:** `gemini-4-hydrogen-medium` | **Size:** 3 pts  
**Depends on:** `CO-002` | **Unblocks:** `CO-021`

## What we're building

Even on a flat-rate Antigravity plan, track what each run would cost in dollars (shadow pricing) and how fast quota is burning. Split usable quota by department and slow down gently before hitting empty.

## How it works

Update `Price` in `internal/inference/pricing.go` with `CachedInputUSDPerMTok` and `ThinkingCountsAsOutput` (default `true`). Add default Dec 2026 rates: `gemini-4-carbon-*` ($4/$20, cached $0.20), `gemini-4-neon-*` ($3/$15, cached $0.15), `gemini-4-hydrogen-*` and `gemini-helium-*` ($1.50/$7.50, cached $0.075), `gemini-3.5-flash-lite` ($0.30/$2.50), and `gemini-2.5-flash-lite` ($0.10/$0.40). Poll `agy usage --json` (same as `agy -p "/usage"`) to read 5-hour and weekly `%` left plus reset times. Compare token burn against real `%` drops to estimate time-to-empty vs. time-to-reset. Enforce a 3-layer budget ledger: (1) global reserve floor (default 10% of 5h and 10% of weekly), (2) per-department slices of the usable pool (default: Backend 35%, Frontend 30%, QA 15% protected, Charters/Audit 10%, Boss 10%), and (3) per-ticket/seat shadow-cost caps. Apply soft brakes per department: at `70%`, drop routine tasks down a tier (`Neon -> Hydrogen -> Helium`) and cut parallel jobs by 1; at `90%`, finish running jobs only; at `100%`, pause new starts until reset or an approved cross-department budget-borrow knock. Keep paid overages off by default.

## Existing code to build on

- `internal/inference/pricing.go`

## Done when

- [ ] `PriceTable.Cost` prices normal input, cached input (95% off), output, and thinking tokens; unknown models return `Known: false`.
- [ ] Validation rejects negative, NaN, infinite, or blank model IDs.
- [ ] Quota poller parses `agy usage --json` (5h/weekly `%` and reset times) and estimates runway ETA.
- [ ] 3-layer budget ledger enforces the 10% reserve floor, department slices (with protected QA), and per-ticket caps.
- [ ] Department brakes trigger at 70% (down-tier), 90% (drain only), and 100% (park or borrow knock); paid overages stay off by default.
- [ ] Shadow USD cost logs per run, seat, ticket, and department.

## How to test

Run `go test -race ./internal/inference/...`. Confirm cached/thinking token math, `agy usage --json` parsing, runway ETA, reserve floor, and 70%/90%/100% brake rules pass.

<details>
<summary>Vision notes</summary>

- Dec 21 #3 (Cost per ticket comparison)
- Dec 21 #18 & #19 (Cost per QA-passed ticket metric)
</details>
