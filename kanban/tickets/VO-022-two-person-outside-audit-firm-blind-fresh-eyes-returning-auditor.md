---
id: "VO-022"
title: "Two-Person Outside Audit Firm (Blind Fresh-Eyes + Returning Auditor)"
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
depends_on: ["VO-011", "VO-012", "VO-021"]
blocks: ["VO-031", "VO-033"]
---

# VO-022: Two-Person Outside Audit Firm (Blind Fresh-Eyes + Returning Auditor)

**Milestone:** `M3` — Multi-Board Engine, Staging & Two-Person Audit Firm  
**Department:** Charters & Audit Firm  
**Owner Role:** Outside Audit Firm | **Model:** `gemini-4-carbon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P1` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `extend`

## Summary

Build the ephemeral two-person outside audit firm that materializes only on scheduled cadence, CEO summon, or metric tripwires: a blind Fresh-Eyes auditor writes its report strictly before seeing history, then reconciles with the longitudinal Returning auditor—preserving dissent and teeing up `Keep / Coach / Replace` + succession options for Jeff.

## Technical Spec

Create `internal/audit/firm.go` reusing `internal/eval/audit.go` rule checks and `shadow.go` scorecards. Triggers: `scheduled`, `summoned`, `threshold` (defect escape spike, rework-loop rate, knock-bounce spike, cost-per-passed-ticket drift). Hard sequence invariant: (1) invoke `fresh_eyes` with ephemeral blank `conversation_id` and history table stripped (`prior_audits = []`), persist hash-locked report; (2) invoke `returning` with longitudinal `audits` history + `fresh_eyes` report; (3) emit `ReconciledAuditReport` listing convergence, **unresolved dissent**, evidence links, `recommendation` (`keep` | `coach` | `replace`), and suggested succession mode (`inherit` | `archive` | `selective`). Zero power to fire or modify charters directly.

## Kairon Reference Paths

- `internal/eval/audit.go`

## Vision Doc Traceability

- Dec 21 #3 (Independent auditor recommends, Jeff decides)
- Dec 21 #4 (Two-person outside firm; blind fresh eyes first; triggers)

## Dependencies

- **Depends on:** `VO-011`, `VO-012`, `VO-021`
- **Blocks:** `VO-031`, `VO-033`

## Acceptance Criteria

- [ ] Unit test verifies `fresh_eyes` prompt context contains zero prior audit IDs, dates, or findings and finishes/hashes before `returning` begins.
- [ ] Threshold tripwire auto-engages the firm and notifies Jeff without Boss approval.
- [ ] Surviving disagreements between the two auditors render side-by-side in `dissent[]` instead of being averaged out.
- [ ] Audit firm holds zero write access to production code, charters, or succession execution APIs.

## QA Handoff Verification

Run `go test -race ./internal/audit/...` verifying strict blind-first ordering, dissent preservation, tripwire firing, and zero execute authority.
