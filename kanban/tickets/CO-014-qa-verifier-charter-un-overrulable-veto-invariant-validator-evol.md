---
id: "CO-014"
title: "QA Verifier Charter & Un-Overrulable Veto Invariant (validator Evolution)"
milestone: "M2"
department: "Charters & Audit Firm"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "QA Verifier"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["cmd/kairon/templates/kiro/agents/validator.json", "cmd/kairon/templates/kiro/agents/validator-prompt.md", "internal/checks"]
depends_on: ["CO-009", "CO-012"]
blocks: ["CO-016", "CO-021", "CO-032"]
---

# CO-014: QA Verifier Charter & Un-Overrulable Veto Invariant (validator Evolution)

**Milestone:** `M2` — Role Charters, Tiered Delegation & Governance Gates  
**Department:** Charters & Audit Firm  
**Owner Role:** QA Verifier | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `adapt`

## Summary

Port Kairon's `validator` and deterministic `internal/checks` into the `qa-verifier` charter with fresh-context clean-worktree execution, write access strictly limited to `tests/` and card verdicts, and a hard SQLite state invariant preventing Boss or Leads from overruling a QA `FAIL`.

## Technical Spec

Author `charters/qa-verifier/charter.yaml` + prompt + `internal/qa/verifier.go`. Pull target `head_sha` solely via `handoff.PrepareQAWorktree`. Allow writes only to `tests/**`, fixtures, and `.office/verdicts/`. Deny all `src/**` edits so QA never fixes what it finds. Run `internal/checks` YAML checks first (cheap deterministic gate) before launching LLM review, plus `flaky_vs_real` and `regression_risk` `gemini-helium-low` helpers. Enforce board transition guard: `QA_FAIL -> DONE` returns `ErrQAVetoImmutable` unless actor is `ceo` with non-empty logged reason.

## Kairon Reference Paths

- `cmd/kairon/templates/kiro/agents/validator.json`
- `cmd/kairon/templates/kiro/agents/validator-prompt.md`
- `internal/checks`

## Vision Doc Traceability

- Dec 21 #16 (QA Verifier charter — approved by Jeff; boss cannot overrule QA fail)

## Dependencies

- **Depends on:** `CO-009`, `CO-012`
- **Blocks:** `CO-016`, `CO-021`, `CO-032`

## Acceptance Criteria

- [ ] QA charter blocks any edit outside `tests/`/`verdicts/` and rejects reading developer personal desk folders.
- [ ] Every `PASS` verdict requires attached evidence (`check_exit_code`, `log_path`, `head_sha`); evidence-free `PASS` is rejected.
- [ ] Boss and Lead actors calling `TransitionCard(card, Done)` on a `QA_FAIL` card fail with `ErrQAVetoImmutable`.
- [ ] CEO override succeeds with mandatory reason and stamps a visible `CEO_OVERRIDE` badge on the card event log.

## QA Handoff Verification

Run `go test -race ./internal/qa/...` covering evidence-less PASS rejection, Boss override refusal, CEO override logging, and `src/` write denial.
