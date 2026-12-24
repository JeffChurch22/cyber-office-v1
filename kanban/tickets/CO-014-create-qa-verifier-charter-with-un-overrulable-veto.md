---
id: "CO-014"
title: "Create QA Verifier Charter with Un-Overrulable Veto"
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

# CO-014: Create QA Verifier Charter with Un-Overrulable Veto

**Owner:** QA Verifier | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-009`, `CO-012` | **Unblocks:** `CO-016`, `CO-021`, `CO-032`

## What we're building

Turn Kairon's `validator` into the QA Verifier charter that tests each exact commit in a clean worktree. It can only write tests and verdicts, and neither Boss nor Leads can override a QA `FAIL`.

## How it works

Add `charters/qa-verifier/charter.yaml`, prompt, and `internal/qa/verifier.go`. Check out the exact `head_sha` only through `handoff.PrepareQAWorktree`. Allow writes only to `tests/**`, fixtures, and `.office/verdicts/` (deny all `src/**` edits so QA never fixes its own bugs). Run cheap deterministic `internal/checks` YAML checks first, then LLM review plus `flaky_vs_real` and `regression_risk` helpers on `gemini-helium-low`. Block `QA_FAIL -> DONE` with `ErrQAVetoImmutable` unless `actor == "ceo"` provides a non-empty logged reason.

## Existing code to build on

- `cmd/kairon/templates/kiro/agents/validator.json`
- `cmd/kairon/templates/kiro/agents/validator-prompt.md`
- `internal/checks`

## Done when

- [ ] QA charter blocks writes outside `tests/` or `verdicts/` and blocks reading developer personal desks.
- [ ] Every `PASS` verdict requires proof (`check_exit_code`, `log_path`, `head_sha`).
- [ ] Boss or Lead calling `TransitionCard(card, Done)` on a `QA_FAIL` card returns `ErrQAVetoImmutable`.
- [ ] CEO override works only with a reason and stamps a `CEO_OVERRIDE` badge in the card event log.

## How to test

Run `go test -race ./internal/qa/...`. Confirm proof-free `PASS` rejection, Boss override block, CEO override log, and `src/` write denial.

<details>
<summary>Vision notes</summary>

- Dec 21 #16 (QA Verifier charter — approved by Jeff; boss cannot overrule QA fail)
</details>
