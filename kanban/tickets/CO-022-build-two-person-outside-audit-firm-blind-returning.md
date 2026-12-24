---
id: "CO-022"
title: "Build Two-Person Outside Audit Firm (Blind + Returning)"
milestone: "M3"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P1"
fast_lane_class: "Architectural"
owner_role: "Outside Audit Firm"
agy_model: "gemini-4-carbon-high"
estimate_pts: 5
kairon_action: "extend"
kairon_paths: ["internal/eval/audit.go"]
depends_on: ["CO-011", "CO-012", "CO-021"]
blocks: ["CO-031", "CO-033"]
---

# CO-022: Build Two-Person Outside Audit Firm (Blind + Returning)

**Owner:** Outside Audit Firm | **Model:** `gemini-4-carbon-high` | **Size:** 5 pts  
**Depends on:** `CO-011`, `CO-012`, `CO-021` | **Unblocks:** `CO-031`, `CO-033`

## What we're building

Create the independent two-person audit team that shows up on schedule, when you call them, or when quality slips. A blind Fresh-Eyes auditor checks first without seeing old reports, then the Returning auditor compares history—keeping any disagreements visible.

## How it works

Create `internal/audit/firm.go` reusing `internal/eval/audit.go` and `shadow.go`. Triggers: `scheduled`, `summoned`, and `threshold` (escaped bugs, rework loops, knock bounces, or cost-per-passed-ticket drift). Strict order: (1) Run `fresh_eyes` with a brand-new `conversation_id` and empty history (`prior_audits = []`), then hash-lock its report; (2) Run `returning` with past `audits` plus the locked `fresh_eyes` report; (3) Output `ReconciledAuditReport` with agreements, side-by-side `dissent[]`, evidence links, `recommendation` (`keep` | `coach` | `replace`), and suggested succession mode (`inherit` | `archive` | `selective`). Auditors have zero power to fire agents or edit charters.

## Existing code to build on

- `internal/eval/audit.go`

## Done when

- [ ] `fresh_eyes` receives zero prior audit IDs, dates, or findings and finishes hash-locked before `returning` starts.
- [ ] Tripwires automatically summon the audit firm and notify you without Boss approval.
- [ ] Disagreements between the two auditors stay visible side-by-side in `dissent[]` instead of getting smoothed over.
- [ ] Audit firm cannot write production code, edit charters, or run succession.

## How to test

Run `go test -race ./internal/audit/...`. Confirm blind-first order, kept dissent, tripwire firing, and zero write/execute authority.

<details>
<summary>Vision notes</summary>

- Dec 21 #3 (Independent auditor recommends, Jeff decides)
- Dec 21 #4 (Two-person outside firm; blind fresh eyes first; triggers)
</details>
