# Cyber Office Spatial OS v1 — Kanban Boards

> Generated deterministically from `kanban/project.json`. Do not edit by hand.

**Basis:** https://github.com/jbrinkman/kairon (formerly jbrinkman/kiro-krew) (MIT)  
**Runtime:** Existing Antigravity plan quota via unmodified `agy` CLI (headless + `agy acp`) on local PC (Linux / WSL2)  
**Total Scope:** 34 tickets · 155 pts · 7 milestones · 6 departments

## 1. Commons Summary Roll-Up

| Milestone | Title | Tickets | Points | Done | Ready | Backlog | Exit Gate |
| :--- | :--- | ---: | ---: | ---: | ---: | ---: | :--- |
| `M0` | Fork Foundation & agy Harness Swap | 6 | 25 | 6 | 0 | 0 | `go test ./...` passes with `NameAgyCLI`, warm multi-turn streaming, workspace-bounded `agy acp`, scoped `permissions.allow`, and Gemini 4 shadow pricing/quota throttling. |
| `M1` | Office State Spine & Three-Way Territory | 5 | 21 | 2 | 3 | 0 | Deterministic path guards reject cross-territory writes, clean-worktree QA-gated merge refuses unverified branches, contractors lose access on close, and succession supports Inherit / Archive / Selective. |
| `M2` | Role Charters, Tiered Delegation & Governance Gates | 6 | 28 | 0 | 1 | 5 | All charters compile to `.agents/agents/<role>/agent.md` + runtime guards; QA veto cannot be overridden by Boss; knock debt, 2x emergency penalties, safety bypass, and 'Boss has a word' pass unit tests. |
| `M3` | Multi-Board Engine, Staging & Two-Person Audit Firm | 5 | 19 | 0 | 0 | 5 | Three board projections never diverge; cold restart reconstructs staging with zero LLM calls; shadow replay compares cost-per-QA-passed-ticket; Fresh-Eyes runs strictly blind before Returning reconciles. |
| `M4` | Local Office Daemon & FPV Takeover API | 3 | 16 | 0 | 0 | 3 | WebSocket clients receive live `step_update`, board, and knock events; `stage_screen` publishes focal diffs/previews; takeover cleanly pauses the agent, logs trust mode, and injects attributed CEO diffs on hand-back. |
| `M5` | PC-First Spatial Shell & GTA-Style FPV Workstations | 6 | 33 | 0 | 0 | 6 | User can walk the 3D office (first- or third-person), read all three wall boards, press E to enter FPV Monaco/preview without spinners, drive and hand back with Watch/Narrate/Step away, and run CEO door/knock/audit controls. |
| `M6` | Lifecycle Proof, Red-Team & v1 Launch | 3 | 13 | 0 | 0 | 3 | E2E lifecycle Playwright + Go suite passes, red-team suite verifies zero containment escapes, `kairon office up` launches cleanly, and cold-restart staging loses zero events. |

### Kairon Reuse Breakdown

| Action | Tickets | Points |
| :--- | ---: | ---: |
| `reuse` | 1 | 2 |
| `adapt` | 9 | 43 |
| `extend` | 8 | 41 |
| `net_new` | 16 | 69 |

## 2. Ready Queue (Unblocked Now)

- **[CO-009](tickets/CO-009-build-git-handoff-tray-and-qa-gated-merge-service.md)** — Build Git Handoff Tray and QA-Gated Merge Service (`M1`, Backend Lead, `gemini-4-neon-medium`, 5 pts)
- **[CO-010](tickets/CO-010-give-contractors-temporary-desks-and-revoke-access-on-close.md)** — Give Contractors Temporary Desks and Revoke Access on Close (`M1`, Staff (Down-Tier), `gemini-4-hydrogen-medium`, 3 pts)
- **[CO-011](tickets/CO-011-add-agent-succession-modes-inherit-archive-or-selective.md)** — Add Agent Succession Modes (Inherit, Archive, or Selective) (`M1`, Backend Lead, `gemini-4-hydrogen-medium`, 3 pts)
- **[CO-012](tickets/CO-012-define-role-charters-and-compile-them-to-antigravity-agents.md)** — Define Role Charters and Compile Them to Antigravity Agents (`M2`, Architect, `gemini-4-carbon-high`, 5 pts)

## 3. Whole Company Board

| Column | Count | Tickets |
| :--- | ---: | :--- |
| Ready | 4 | `CO-009`, `CO-010`, `CO-011`, `CO-012` |
| Backlog (Blocked) | 22 | `CO-013`, `CO-014`, `CO-015`, `CO-016`, `CO-017`, `CO-018`, `CO-019`, `CO-020`, `CO-021`, `CO-022`, `CO-023`, `CO-024`, `CO-025`, `CO-026`, `CO-027`, `CO-028`, `CO-029`, `CO-030`, `CO-031`, `CO-032`, `CO-033`, `CO-034` |
| In Progress | 0 | — |
| Handoff Tray (QA) | 0 | — |
| Done | 8 | `CO-001`, `CO-002`, `CO-003`, `CO-004`, `CO-005`, `CO-006`, `CO-007`, `CO-008` |

### Full Ticket Index

| ID | Title | Milestone | Department | Priority | Class | Role | `agy` Model | Pts | Depends On |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-001](tickets/CO-001-fork-jbrinkman-kairon-establish-cyber-office-repo-layout.md) | Fork jbrinkman/kairon & Establish Cyber Office Repo Layout | `M0` | Platform & Harness | `P0` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 2 | — |
| [CO-002](tickets/CO-002-implement-agy-headless-inference-backend-internal-inference-agyc.md) | Implement agy Headless Inference Backend (internal/inference/agycli.go) | `M0` | Platform & Harness | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-001 |
| [CO-003](tickets/CO-003-keep-agy-sessions-open-across-turns-stream-json.md) | Keep agy Sessions Open Across Turns (stream-json) | `M0` | Platform & Harness | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-002 |
| [CO-004](tickets/CO-004-switch-live-agent-chat-from-kiro-cli-to-agy-acp-client.md) | Switch Live Agent Chat from kiro-cli to agy (ACP Client) | `M0` | Platform & Harness | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-001 |
| [CO-005](tickets/CO-005-switch-worker-and-intake-spawners-to-agy.md) | Switch Worker and Intake Spawners to agy | `M0` | Platform & Harness | `P0` | `Standard` | Backend Lead | `gemini-4-neon-medium` | 5 | CO-002, CO-003 |
| [CO-006](tickets/CO-006-track-quota-department-budgets-and-gemini-4-cost-estimates.md) | Track Quota, Department Budgets, and Gemini 4 Cost Estimates | `M0` | Platform & Harness | `P1` | `Standard` | Staff (Down-Tier) | `gemini-4-hydrogen-medium` | 3 | CO-002 |
| [CO-007](tickets/CO-007-add-sqlite-state-database-and-append-only-event-log.md) | Add SQLite State Database and Append-Only Event Log | `M1` | Governance & State | `P0` | `Architectural` | Architect | `gemini-4-carbon-high` | 5 | CO-001 |
| [CO-008](tickets/CO-008-enforce-three-way-file-ownership-rules.md) | Enforce Three-Way File Ownership Rules | `M1` | Governance & State | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-005, CO-007 |
| [CO-009](tickets/CO-009-build-git-handoff-tray-and-qa-gated-merge-service.md) | Build Git Handoff Tray and QA-Gated Merge Service | `M1` | Governance & State | `P0` | `Standard` | Backend Lead | `gemini-4-neon-medium` | 5 | CO-008 |
| [CO-010](tickets/CO-010-give-contractors-temporary-desks-and-revoke-access-on-close.md) | Give Contractors Temporary Desks and Revoke Access on Close | `M1` | Governance & State | `P1` | `Standard` | Staff (Down-Tier) | `gemini-4-hydrogen-medium` | 3 | CO-008 |
| [CO-011](tickets/CO-011-add-agent-succession-modes-inherit-archive-or-selective.md) | Add Agent Succession Modes (Inherit, Archive, or Selective) | `M1` | Governance & State | `P1` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-007, CO-008 |
| [CO-012](tickets/CO-012-define-role-charters-and-compile-them-to-antigravity-agents.md) | Define Role Charters and Compile Them to Antigravity Agents | `M2` | Charters & Audit Firm | `P0` | `Architectural` | Architect | `gemini-4-carbon-high` | 5 | CO-005, CO-008 |
| [CO-013](tickets/CO-013-create-boss-orchestrator-charter-and-6-cheap-decision-helpers.md) | Create Boss / Orchestrator Charter and 6 Cheap Decision Helpers | `M2` | Charters & Audit Firm | `P0` | `Architectural` | Boss | `gemini-4-carbon-high` | 5 | CO-012 |
| [CO-014](tickets/CO-014-create-qa-verifier-charter-with-un-overrulable-veto.md) | Create QA Verifier Charter with Un-Overrulable Veto | `M2` | Charters & Audit Firm | `P0` | `Architectural` | QA Verifier | `gemini-4-neon-high` | 5 | CO-009, CO-012 |
| [CO-015](tickets/CO-015-create-architect-spec-charter-and-non-mergeable-sandbox.md) | Create Architect / Spec Charter and Non-Mergeable Sandbox | `M2` | Charters & Audit Firm | `P1` | `Standard` | Architect | `gemini-4-carbon-high` | 3 | CO-009, CO-012 |
| [CO-016](tickets/CO-016-add-department-leads-staff-charters-and-tiered-delegation.md) | Add Department Leads, Staff Charters, and Tiered Delegation | `M2` | Charters & Audit Firm | `P0` | `Standard` | Backend Lead | `gemini-4-neon-high` | 5 | CO-012, CO-013, CO-014 |
| [CO-017](tickets/CO-017-add-ceo-knock-gate-debt-ledger-and-boss-has-a-word.md) | Add CEO Knock Gate, Debt Ledger, and 'Boss Has a Word' | `M2` | Charters & Audit Firm | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-007, CO-013 |
| [CO-018](tickets/CO-018-build-three-board-view-engine-roll-up-company-and-department.md) | Build Three-Board View Engine (Roll-Up, Company, and Department) | `M3` | Charters & Audit Firm | `P0` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-007, CO-009 |
| [CO-019](tickets/CO-019-add-zero-cost-away-staging-and-standup-briefing.md) | Add Zero-Cost Away Staging and Standup Briefing | `M3` | Charters & Audit Firm | `P1` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-007, CO-018 |
| [CO-020](tickets/CO-020-add-private-room-ad-hoc-meeting-runner.md) | Add Private Room Ad-Hoc Meeting Runner | `M3` | Charters & Audit Firm | `P2` | `Standard` | Staff (Down-Tier) | `gemini-4-hydrogen-medium` | 3 | CO-003, CO-018 |
| [CO-021](tickets/CO-021-replay-finished-tickets-to-shadow-test-new-models.md) | Replay Finished Tickets to Shadow-Test New Models | `M3` | Charters & Audit Firm | `P1` | `Architectural` | QA Verifier | `gemini-4-neon-high` | 5 | CO-006, CO-009, CO-014 |
| [CO-022](tickets/CO-022-build-two-person-outside-audit-firm-blind-returning.md) | Build Two-Person Outside Audit Firm (Blind + Returning) | `M3` | Charters & Audit Firm | `P1` | `Architectural` | Outside Audit Firm | `gemini-4-carbon-high` | 5 | CO-011, CO-012, CO-021 |
| [CO-023](tickets/CO-023-build-local-office-server-and-websocket-daemon-kairon-office-ser.md) | Build Local Office Server and WebSocket Daemon (kairon office serve) | `M4` | Daemon & Takeover API | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-004, CO-017, CO-018, CO-019 |
| [CO-024](tickets/CO-024-stage-desk-screen-content-and-safe-preview-proxy.md) | Stage Desk Screen Content and Safe Preview Proxy | `M4` | Daemon & Takeover API | `P0` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-023 |
| [CO-025](tickets/CO-025-add-desk-control-takeover-diff-attribution-and-watch-modes.md) | Add Desk Control Takeover, Diff Attribution, and Watch Modes | `M4` | Daemon & Takeover API | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 8 | CO-004, CO-023, CO-024 |
| [CO-026](tickets/CO-026-set-up-3d-office-web-app-with-2d-low-power-toggle-web.md) | Set Up 3D Office Web App with 2D Low-Power Toggle (web/) | `M5` | Spatial Shell & FPV UI | `P0` | `Architectural` | Frontend Lead | `gemini-4-neon-high` | 5 | CO-001, CO-023 |
| [CO-027](tickets/CO-027-build-3d-office-layout-and-floor-plan-editor.md) | Build 3D Office Layout and Floor-Plan Editor | `M5` | Spatial Shell & FPV UI | `P0` | `Standard` | Frontend Lead | `gemini-4-neon-medium` | 5 | CO-026 |
| [CO-028](tickets/CO-028-mount-readable-kanban-boards-on-the-3d-office-walls.md) | Mount Readable Kanban Boards on the 3D Office Walls | `M5` | Spatial Shell & FPV UI | `P0` | `Standard` | Frontend Lead | `gemini-4-hydrogen-high` | 5 | CO-018, CO-027 |
| [CO-029](tickets/CO-029-add-gta-style-sit-down-desk-view-with-code-editor-and-preview.md) | Add GTA-Style Sit-Down Desk View with Code Editor and Preview | `M5` | Spatial Shell & FPV UI | `P0` | `Architectural` | Frontend Lead | `gemini-4-neon-high` | 8 | CO-024, CO-027 |
| [CO-030](tickets/CO-030-add-live-takeover-controls-and-watch-narrate-step-away-switcher.md) | Add Live Takeover Controls and Watch/Narrate/Step-Away Switcher | `M5` | Spatial Shell & FPV UI | `P0` | `Standard` | Frontend Lead | `gemini-4-neon-medium` | 5 | CO-025, CO-029 |
| [CO-031](tickets/CO-031-build-ceo-office-console-door-toggle-and-audit-succession-desk.md) | Build CEO Office Console, Door Toggle, and Audit/Succession Desk | `M5` | Spatial Shell & FPV UI | `P1` | `Standard` | Frontend Lead | `gemini-4-hydrogen-high` | 5 | CO-017, CO-022, CO-028, CO-029 |
| [CO-032](tickets/CO-032-prove-the-full-v1-job-flow-end-to-end.md) | Prove the Full v1 Job Flow End to End | `M6` | QA & Launch Gate | `P0` | `Architectural` | QA Verifier | `gemini-4-neon-high` | 5 | CO-014, CO-016, CO-030, CO-031 |
| [CO-033](tickets/CO-033-run-security-and-governance-red-team-tests.md) | Run Security and Governance Red-Team Tests | `M6` | QA & Launch Gate | `P0` | `Architectural` | QA Verifier | `gemini-4-carbon-high` | 5 | CO-010, CO-017, CO-022, CO-032 |
| [CO-034](tickets/CO-034-add-one-command-launcher-kairon-office-up-restart-test-and-runbo.md) | Add One-Command Launcher (kairon office up), Restart Test, and Runbook | `M6` | QA & Launch Gate | `P1` | `Standard` | Boss | `gemini-4-hydrogen-medium` | 3 | CO-032, CO-033 |

## 4. Department Boards

### Platform & Harness (Lead: Backend Lead)

Kairon fork baseline, `agy` headless/stream/ACP adapters, permission scoping, and quota/shadow pricing.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-001](tickets/CO-001-fork-jbrinkman-kairon-establish-cyber-office-repo-layout.md) | Fork jbrinkman/kairon & Establish Cyber Office Repo Layout | `Done` | `P0` | 2 | `gemini-4-hydrogen-medium` |
| [CO-002](tickets/CO-002-implement-agy-headless-inference-backend-internal-inference-agyc.md) | Implement agy Headless Inference Backend (internal/inference/agycli.go) | `Done` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-003](tickets/CO-003-keep-agy-sessions-open-across-turns-stream-json.md) | Keep agy Sessions Open Across Turns (stream-json) | `Done` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-004](tickets/CO-004-switch-live-agent-chat-from-kiro-cli-to-agy-acp-client.md) | Switch Live Agent Chat from kiro-cli to agy (ACP Client) | `Done` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-005](tickets/CO-005-switch-worker-and-intake-spawners-to-agy.md) | Switch Worker and Intake Spawners to agy | `Done` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-006](tickets/CO-006-track-quota-department-budgets-and-gemini-4-cost-estimates.md) | Track Quota, Department Budgets, and Gemini 4 Cost Estimates | `Done` | `P1` | 3 | `gemini-4-hydrogen-medium` |

### Governance & State (Lead: Backend Lead)

SQLite event log, three-way territory guards, Git worktree Handoff Tray, contractor revocation, and seat succession.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-007](tickets/CO-007-add-sqlite-state-database-and-append-only-event-log.md) | Add SQLite State Database and Append-Only Event Log | `Done` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-008](tickets/CO-008-enforce-three-way-file-ownership-rules.md) | Enforce Three-Way File Ownership Rules | `Done` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-009](tickets/CO-009-build-git-handoff-tray-and-qa-gated-merge-service.md) | Build Git Handoff Tray and QA-Gated Merge Service | `Ready` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-010](tickets/CO-010-give-contractors-temporary-desks-and-revoke-access-on-close.md) | Give Contractors Temporary Desks and Revoke Access on Close | `Ready` | `P1` | 3 | `gemini-4-hydrogen-medium` |
| [CO-011](tickets/CO-011-add-agent-succession-modes-inherit-archive-or-selective.md) | Add Agent Succession Modes (Inherit, Archive, or Selective) | `Ready` | `P1` | 3 | `gemini-4-hydrogen-medium` |

### Charters & Audit Firm (Lead: Architect)

Machine-enforced role charters, tiered delegation, knock gate/debt ledger, multi-board projections, away staging, and two-person outside audits.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-012](tickets/CO-012-define-role-charters-and-compile-them-to-antigravity-agents.md) | Define Role Charters and Compile Them to Antigravity Agents | `Ready` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-013](tickets/CO-013-create-boss-orchestrator-charter-and-6-cheap-decision-helpers.md) | Create Boss / Orchestrator Charter and 6 Cheap Decision Helpers | `Backlog` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-014](tickets/CO-014-create-qa-verifier-charter-with-un-overrulable-veto.md) | Create QA Verifier Charter with Un-Overrulable Veto | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-015](tickets/CO-015-create-architect-spec-charter-and-non-mergeable-sandbox.md) | Create Architect / Spec Charter and Non-Mergeable Sandbox | `Backlog` | `P1` | 3 | `gemini-4-carbon-high` |
| [CO-016](tickets/CO-016-add-department-leads-staff-charters-and-tiered-delegation.md) | Add Department Leads, Staff Charters, and Tiered Delegation | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-017](tickets/CO-017-add-ceo-knock-gate-debt-ledger-and-boss-has-a-word.md) | Add CEO Knock Gate, Debt Ledger, and 'Boss Has a Word' | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-018](tickets/CO-018-build-three-board-view-engine-roll-up-company-and-department.md) | Build Three-Board View Engine (Roll-Up, Company, and Department) | `Backlog` | `P0` | 3 | `gemini-4-hydrogen-medium` |
| [CO-019](tickets/CO-019-add-zero-cost-away-staging-and-standup-briefing.md) | Add Zero-Cost Away Staging and Standup Briefing | `Backlog` | `P1` | 3 | `gemini-4-hydrogen-medium` |
| [CO-020](tickets/CO-020-add-private-room-ad-hoc-meeting-runner.md) | Add Private Room Ad-Hoc Meeting Runner | `Backlog` | `P2` | 3 | `gemini-4-hydrogen-medium` |
| [CO-021](tickets/CO-021-replay-finished-tickets-to-shadow-test-new-models.md) | Replay Finished Tickets to Shadow-Test New Models | `Backlog` | `P1` | 5 | `gemini-4-neon-high` |
| [CO-022](tickets/CO-022-build-two-person-outside-audit-firm-blind-returning.md) | Build Two-Person Outside Audit Firm (Blind + Returning) | `Backlog` | `P1` | 5 | `gemini-4-carbon-high` |

### Daemon & Takeover API (Lead: Backend Lead)

Local HTTP/WebSocket daemon, workstation screen staging, and live FPV takeover/diff-attribution bridge.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-023](tickets/CO-023-build-local-office-server-and-websocket-daemon-kairon-office-ser.md) | Build Local Office Server and WebSocket Daemon (kairon office serve) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-024](tickets/CO-024-stage-desk-screen-content-and-safe-preview-proxy.md) | Stage Desk Screen Content and Safe Preview Proxy | `Backlog` | `P0` | 3 | `gemini-4-hydrogen-medium` |
| [CO-025](tickets/CO-025-add-desk-control-takeover-diff-attribution-and-watch-modes.md) | Add Desk Control Takeover, Diff Attribution, and Watch Modes | `Backlog` | `P0` | 8 | `gemini-4-neon-high` |

### Spatial Shell & FPV UI (Lead: Frontend Lead)

WebXR-ready React Three Fiber 3D office, diegetic wall Kanban boards, GTA-style FPV workstation mode, takeover HUD, and CEO office UI.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-026](tickets/CO-026-set-up-3d-office-web-app-with-2d-low-power-toggle-web.md) | Set Up 3D Office Web App with 2D Low-Power Toggle (web/) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-027](tickets/CO-027-build-3d-office-layout-and-floor-plan-editor.md) | Build 3D Office Layout and Floor-Plan Editor | `Backlog` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-028](tickets/CO-028-mount-readable-kanban-boards-on-the-3d-office-walls.md) | Mount Readable Kanban Boards on the 3D Office Walls | `Backlog` | `P0` | 5 | `gemini-4-hydrogen-high` |
| [CO-029](tickets/CO-029-add-gta-style-sit-down-desk-view-with-code-editor-and-preview.md) | Add GTA-Style Sit-Down Desk View with Code Editor and Preview | `Backlog` | `P0` | 8 | `gemini-4-neon-high` |
| [CO-030](tickets/CO-030-add-live-takeover-controls-and-watch-narrate-step-away-switcher.md) | Add Live Takeover Controls and Watch/Narrate/Step-Away Switcher | `Backlog` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-031](tickets/CO-031-build-ceo-office-console-door-toggle-and-audit-succession-desk.md) | Build CEO Office Console, Door Toggle, and Audit/Succession Desk | `Backlog` | `P1` | 5 | `gemini-4-hydrogen-high` |

### QA & Launch Gate (Lead: QA Verifier)

End-to-end lifecycle proof, governance red-team suite, single-command launcher, cold-restart staging verification, and v1 runbook.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-032](tickets/CO-032-prove-the-full-v1-job-flow-end-to-end.md) | Prove the Full v1 Job Flow End to End | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-033](tickets/CO-033-run-security-and-governance-red-team-tests.md) | Run Security and Governance Red-Team Tests | `Backlog` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-034](tickets/CO-034-add-one-command-launcher-kairon-office-up-restart-test-and-runbo.md) | Add One-Command Launcher (kairon office up), Restart Test, and Runbook | `Backlog` | `P1` | 3 | `gemini-4-hydrogen-medium` |

## 5. Explicit v2 Non-Goals (Out of Scope for v1)

- Personal Lounge / personal-life space (calendar, shows, web browsing, food-ordering service agents) — explicitly v2 per Dec 21 #13.
- Game Room (board games, multiplayer chess, game engine hosting) — explicitly excluded from first build per Dec 20.
- Native Meta Quest VR build — v1 ships PC-first on WebXR-ready React Three Fiber so scenes reuse directly in v2.
- Bespoke character personalities, avatars, and voice acting — explicitly deferred until role charters and containment are audited per Dec 21 #14.
- Multi-tenant cloud SaaS or pooling personal Antigravity plan quotas across multiple humans — forbidden by Antigravity ToS; solo local use in v1.
