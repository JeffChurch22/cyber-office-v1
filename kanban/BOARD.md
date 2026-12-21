# Cyber Office Spatial OS v1 — Kanban Boards

> Generated deterministically from `kanban/project.json`. Do not edit by hand.

**Basis:** https://github.com/jbrinkman/kairon (formerly jbrinkman/kiro-krew) (MIT)  
**Runtime:** Existing Antigravity plan quota via unmodified `agy` CLI (headless + `agy acp`) on local PC (Linux / WSL2)  
**Total Scope:** 34 tickets · 155 pts · 7 milestones · 6 departments

## 1. Commons Summary Roll-Up

| Milestone | Title | Tickets | Points | Ready | Backlog | Exit Gate |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- |
| `M0` | Fork Foundation & agy Harness Swap | 6 | 25 | 1 | 5 | `go test ./...` passes with `NameAgyCLI`, warm multi-turn streaming, workspace-bounded `agy acp`, scoped `permissions.allow`, and Gemini 4 shadow pricing/quota throttling. |
| `M1` | Office State Spine & Three-Way Territory | 5 | 21 | 0 | 5 | Deterministic path guards reject cross-territory writes, clean-worktree QA-gated merge refuses unverified branches, contractors lose access on close, and succession supports Inherit / Archive / Selective. |
| `M2` | Role Charters, Tiered Delegation & Governance Gates | 6 | 28 | 0 | 6 | All charters compile to `.agents/agents/<role>/agent.md` + runtime guards; QA veto cannot be overridden by Boss; knock debt, 2x emergency penalties, safety bypass, and 'Boss has a word' pass unit tests. |
| `M3` | Multi-Board Engine, Staging & Two-Person Audit Firm | 5 | 19 | 0 | 5 | Three board projections never diverge; cold restart reconstructs staging with zero LLM calls; shadow replay compares cost-per-QA-passed-ticket; Fresh-Eyes runs strictly blind before Returning reconciles. |
| `M4` | Local Office Daemon & FPV Takeover API | 3 | 16 | 0 | 3 | WebSocket clients receive live `step_update`, board, and knock events; `stage_screen` publishes focal diffs/previews; takeover cleanly pauses the agent, logs trust mode, and injects attributed CEO diffs on hand-back. |
| `M5` | PC-First Spatial Shell & GTA-Style FPV Workstations | 6 | 33 | 0 | 6 | User can walk the 3D office (first- or third-person), read all three wall boards, press E to enter FPV Monaco/preview without spinners, drive and hand back with Watch/Narrate/Step away, and run CEO door/knock/audit controls. |
| `M6` | Lifecycle Proof, Red-Team & v1 Launch | 3 | 13 | 0 | 3 | E2E lifecycle Playwright + Go suite passes, red-team suite verifies zero containment escapes, `kairon office up` launches cleanly, and cold-restart staging loses zero events. |

### Kairon Reuse Breakdown

| Action | Tickets | Points |
| :--- | ---: | ---: |
| `reuse` | 1 | 2 |
| `adapt` | 9 | 43 |
| `extend` | 8 | 41 |
| `net_new` | 16 | 69 |

## 2. Ready Queue (Unblocked Now)

- **[CO-001](tickets/CO-001-fork-jbrinkman-kairon-establish-cyber-office-repo-layout.md)** — Fork jbrinkman/kairon & Establish Cyber Office Repo Layout (`M0`, Backend Lead, `gemini-4-hydrogen-medium`, 2 pts)

## 3. Whole Company Board

| Column | Count | Tickets |
| :--- | ---: | :--- |
| Ready | 1 | `CO-001` |
| Backlog (Blocked) | 33 | `CO-002`, `CO-003`, `CO-004`, `CO-005`, `CO-006`, `CO-007`, `CO-008`, `CO-009`, `CO-010`, `CO-011`, `CO-012`, `CO-013`, `CO-014`, `CO-015`, `CO-016`, `CO-017`, `CO-018`, `CO-019`, `CO-020`, `CO-021`, `CO-022`, `CO-023`, `CO-024`, `CO-025`, `CO-026`, `CO-027`, `CO-028`, `CO-029`, `CO-030`, `CO-031`, `CO-032`, `CO-033`, `CO-034` |
| In Progress | 0 | — |
| Handoff Tray (QA) | 0 | — |
| Done | 0 | — |

### Full Ticket Index

| ID | Title | Milestone | Department | Priority | Class | Role | `agy` Model | Pts | Depends On |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-001](tickets/CO-001-fork-jbrinkman-kairon-establish-cyber-office-repo-layout.md) | Fork jbrinkman/kairon & Establish Cyber Office Repo Layout | `M0` | Platform & Harness | `P0` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 2 | — |
| [CO-002](tickets/CO-002-implement-agy-headless-inference-backend-internal-inference-agyc.md) | Implement agy Headless Inference Backend (internal/inference/agycli.go) | `M0` | Platform & Harness | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-001 |
| [CO-003](tickets/CO-003-warm-multi-turn-stream-session-adapter-agy-input-format-stream-j.md) | Warm Multi-Turn Stream Session Adapter (agy --input-format stream-json) | `M0` | Platform & Harness | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-002 |
| [CO-004](tickets/CO-004-port-acp-interactive-client-from-kiro-cli-acp-to-agy-acp-interna.md) | Port ACP Interactive Client from kiro-cli acp to agy acp (internal/acp/client.go) | `M0` | Platform & Harness | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-001 |
| [CO-005](tickets/CO-005-migrate-worker-manager-unattended-intake-spawners-to-agy.md) | Migrate Worker Manager & Unattended Intake Spawners to agy | `M0` | Platform & Harness | `P0` | `Standard` | Backend Lead | `gemini-4-neon-medium` | 5 | CO-002, CO-003 |
| [CO-006](tickets/CO-006-subscription-quota-monitor-dept-budgets-gemini-4-shadow-pricing.md) | Subscription Quota Monitor, Dept Budgets & Gemini 4 Shadow Pricing | `M0` | Platform & Harness | `P1` | `Standard` | Staff (Down-Tier) | `gemini-4-hydrogen-medium` | 3 | CO-002 |
| [CO-007](tickets/CO-007-sqlite-office-state-store-append-only-event-log-internal-store.md) | SQLite Office State Store & Append-Only Event Log (internal/store/) | `M1` | Governance & State | `P0` | `Architectural` | Architect | `gemini-4-carbon-high` | 5 | CO-001 |
| [CO-008](tickets/CO-008-three-way-territory-guard-personal-project-handoff-tray.md) | Three-Way Territory Guard (Personal / Project / Handoff Tray) | `M1` | Governance & State | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-005, CO-007 |
| [CO-009](tickets/CO-009-git-worktree-handoff-tray-deterministic-qa-gated-merge-service.md) | Git Worktree Handoff Tray & Deterministic QA-Gated Merge Service | `M1` | Governance & State | `P0` | `Standard` | Backend Lead | `gemini-4-neon-medium` | 5 | CO-008 |
| [CO-010](tickets/CO-010-contractor-ephemeral-hot-desk-ticket-close-access-revocation.md) | Contractor Ephemeral Hot-Desk & Ticket-Close Access Revocation | `M1` | Governance & State | `P1` | `Standard` | Staff (Down-Tier) | `gemini-4-hydrogen-medium` | 3 | CO-008 |
| [CO-011](tickets/CO-011-permanent-seat-succession-engine-inherit-archive-selective.md) | Permanent Seat Succession Engine (Inherit / Archive / Selective) | `M1` | Governance & State | `P1` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-007, CO-008 |
| [CO-012](tickets/CO-012-machine-enforced-role-charter-schema-kiro-agents-compiler.md) | Machine-Enforced Role Charter Schema & .kiro -> .agents Compiler | `M2` | Charters & Audit Firm | `P0` | `Architectural` | Architect | `gemini-4-carbon-high` | 5 | CO-005, CO-008 |
| [CO-013](tickets/CO-013-boss-orchestrator-charter-cheap-tier-decision-helpers-krew-lead.md) | Boss / Orchestrator Charter & Cheap-Tier Decision Helpers (krew-lead Evolution) | `M2` | Charters & Audit Firm | `P0` | `Architectural` | Boss | `gemini-4-carbon-high` | 5 | CO-012 |
| [CO-014](tickets/CO-014-qa-verifier-charter-un-overrulable-veto-invariant-validator-evol.md) | QA Verifier Charter & Un-Overrulable Veto Invariant (validator Evolution) | `M2` | Charters & Audit Firm | `P0` | `Architectural` | QA Verifier | `gemini-4-neon-high` | 5 | CO-009, CO-012 |
| [CO-015](tickets/CO-015-architect-spec-charter-non-mergeable-prototype-sandbox.md) | Architect / Spec Charter & Non-Mergeable Prototype Sandbox | `M2` | Charters & Audit Firm | `P1` | `Standard` | Architect | `gemini-4-carbon-high` | 3 | CO-012 |
| [CO-016](tickets/CO-016-working-department-leads-staff-tiered-delegation-engine.md) | Working Department Leads, Staff & Tiered Delegation Engine | `M2` | Charters & Audit Firm | `P0` | `Standard` | Backend Lead | `gemini-4-neon-high` | 5 | CO-012, CO-013, CO-014 |
| [CO-017](tickets/CO-017-ceo-knock-gate-budget-debt-ledger-boss-has-a-word-workflow.md) | CEO Knock Gate, Budget/Debt Ledger & 'Boss Has a Word' Workflow | `M2` | Charters & Audit Firm | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-007, CO-013 |
| [CO-018](tickets/CO-018-unified-three-board-projection-engine-roll-up-company-department.md) | Unified Three-Board Projection Engine (Roll-Up, Company & Department Boards) | `M3` | Charters & Audit Firm | `P0` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-007, CO-009 |
| [CO-019](tickets/CO-019-zero-cost-away-staging-exception-based-standup-briefing-generato.md) | Zero-Cost Away Staging & Exception-Based Standup Briefing Generator | `M3` | Charters & Audit Firm | `P1` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-007, CO-018 |
| [CO-020](tickets/CO-020-private-room-ad-hoc-multi-agent-meeting-coordinator.md) | Private Room Ad-Hoc Multi-Agent Meeting Coordinator | `M3` | Charters & Audit Firm | `P2` | `Standard` | Staff (Down-Tier) | `gemini-4-hydrogen-medium` | 3 | CO-003, CO-018 |
| [CO-021](tickets/CO-021-frozen-sha-ticket-replay-candidate-model-shadow-trial-runner.md) | Frozen-SHA Ticket Replay & Candidate Model Shadow-Trial Runner | `M3` | Charters & Audit Firm | `P1` | `Architectural` | QA Verifier | `gemini-4-neon-high` | 5 | CO-006, CO-009, CO-014 |
| [CO-022](tickets/CO-022-two-person-outside-audit-firm-blind-fresh-eyes-returning-auditor.md) | Two-Person Outside Audit Firm (Blind Fresh-Eyes + Returning Auditor) | `M3` | Charters & Audit Firm | `P1` | `Architectural` | Outside Audit Firm | `gemini-4-carbon-high` | 5 | CO-011, CO-012, CO-021 |
| [CO-023](tickets/CO-023-office-http-websocket-daemon-kairon-office-serve.md) | Office HTTP + WebSocket Daemon (kairon office serve) | `M4` | Daemon & Takeover API | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 5 | CO-004, CO-017, CO-018, CO-019 |
| [CO-024](tickets/CO-024-workstation-staged-surface-publisher-preview-proxy.md) | Workstation Staged-Surface Publisher & Preview Proxy | `M4` | Daemon & Takeover API | `P0` | `Standard` | Backend Lead | `gemini-4-hydrogen-medium` | 3 | CO-023 |
| [CO-025](tickets/CO-025-explicit-fpv-control-takeover-diff-attribution-behavior-mode-ses.md) | Explicit FPV Control Takeover, Diff Attribution & Behavior-Mode Session Bridge | `M4` | Daemon & Takeover API | `P0` | `Architectural` | Backend Lead | `gemini-4-neon-high` | 8 | CO-004, CO-023, CO-024 |
| [CO-026](tickets/CO-026-scaffold-webxr-ready-pc-spatial-shell-web-vite-react-ts-r3f.md) | Scaffold WebXR-Ready PC Spatial Shell (web/ — Vite + React + TS + R3F) | `M5` | Spatial Shell & FPV UI | `P0` | `Architectural` | Frontend Lead | `gemini-4-neon-high` | 5 | CO-001, CO-023 |
| [CO-027](tickets/CO-027-build-office-spatial-layout-commons-clusters-private-rooms-ceo-o.md) | Build Office Spatial Layout: Commons, Clusters, Private Rooms & CEO Office | `M5` | Spatial Shell & FPV UI | `P0` | `Standard` | Frontend Lead | `gemini-4-neon-medium` | 5 | CO-026 |
| [CO-028](tickets/CO-028-in-world-diegetic-wall-kanban-boards-roll-up-company-department.md) | In-World Diegetic Wall Kanban Boards (Roll-Up, Company & Department) | `M5` | Spatial Shell & FPV UI | `P0` | `Standard` | Frontend Lead | `gemini-4-hydrogen-high` | 5 | CO-018, CO-027 |
| [CO-029](tickets/CO-029-gta-5-style-sit-down-fpv-workstation-mode-embedded-monaco-previe.md) | GTA 5-Style Sit-Down FPV Workstation Mode & Embedded Monaco/Preview | `M5` | Spatial Shell & FPV UI | `P0` | `Architectural` | Frontend Lead | `gemini-4-neon-high` | 8 | CO-024, CO-027 |
| [CO-030](tickets/CO-030-live-takeover-hud-zero-friction-watch-narrate-step-away-switcher.md) | Live Takeover HUD & Zero-Friction 'Watch / Narrate / Step Away' Switcher | `M5` | Spatial Shell & FPV UI | `P0` | `Standard` | Frontend Lead | `gemini-4-neon-medium` | 5 | CO-025, CO-029 |
| [CO-031](tickets/CO-031-ceo-office-command-suite-open-door-signal-audit-succession-desk.md) | CEO Office Command Suite, Open-Door Signal & Audit/Succession Desk | `M5` | Spatial Shell & FPV UI | `P1` | `Standard` | Frontend Lead | `gemini-4-hydrogen-high` | 5 | CO-017, CO-022, CO-028, CO-029 |
| [CO-032](tickets/CO-032-end-to-end-v1-job-lifecycle-proof-boss-tiered-lead-fpv-qa-pass.md) | End-to-End v1 Job Lifecycle Proof (Boss -> Tiered Lead -> FPV -> QA Pass) | `M6` | QA & Launch Gate | `P0` | `Architectural` | QA Verifier | `gemini-4-neon-high` | 5 | CO-014, CO-016, CO-030, CO-031 |
| [CO-033](tickets/CO-033-governance-territory-knock-budget-red-team-suite.md) | Governance, Territory & Knock-Budget Red-Team Suite | `M6` | QA & Launch Gate | `P0` | `Architectural` | QA Verifier | `gemini-4-carbon-high` | 5 | CO-010, CO-017, CO-022, CO-032 |
| [CO-034](tickets/CO-034-single-command-kairon-office-up-launcher-cold-restart-proof-v1-r.md) | Single-Command kairon office up Launcher, Cold-Restart Proof & v1 Runbook | `M6` | QA & Launch Gate | `P1` | `Standard` | Boss | `gemini-4-hydrogen-medium` | 3 | CO-032, CO-033 |

## 4. Department Boards

### Platform & Harness (Lead: Backend Lead)

Kairon fork baseline, `agy` headless/stream/ACP adapters, permission scoping, and quota/shadow pricing.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-001](tickets/CO-001-fork-jbrinkman-kairon-establish-cyber-office-repo-layout.md) | Fork jbrinkman/kairon & Establish Cyber Office Repo Layout | `Ready` | `P0` | 2 | `gemini-4-hydrogen-medium` |
| [CO-002](tickets/CO-002-implement-agy-headless-inference-backend-internal-inference-agyc.md) | Implement agy Headless Inference Backend (internal/inference/agycli.go) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-003](tickets/CO-003-warm-multi-turn-stream-session-adapter-agy-input-format-stream-j.md) | Warm Multi-Turn Stream Session Adapter (agy --input-format stream-json) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-004](tickets/CO-004-port-acp-interactive-client-from-kiro-cli-acp-to-agy-acp-interna.md) | Port ACP Interactive Client from kiro-cli acp to agy acp (internal/acp/client.go) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-005](tickets/CO-005-migrate-worker-manager-unattended-intake-spawners-to-agy.md) | Migrate Worker Manager & Unattended Intake Spawners to agy | `Backlog` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-006](tickets/CO-006-subscription-quota-monitor-dept-budgets-gemini-4-shadow-pricing.md) | Subscription Quota Monitor, Dept Budgets & Gemini 4 Shadow Pricing | `Backlog` | `P1` | 3 | `gemini-4-hydrogen-medium` |

### Governance & State (Lead: Backend Lead)

SQLite event log, three-way territory guards, Git worktree Handoff Tray, contractor revocation, and seat succession.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-007](tickets/CO-007-sqlite-office-state-store-append-only-event-log-internal-store.md) | SQLite Office State Store & Append-Only Event Log (internal/store/) | `Backlog` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-008](tickets/CO-008-three-way-territory-guard-personal-project-handoff-tray.md) | Three-Way Territory Guard (Personal / Project / Handoff Tray) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-009](tickets/CO-009-git-worktree-handoff-tray-deterministic-qa-gated-merge-service.md) | Git Worktree Handoff Tray & Deterministic QA-Gated Merge Service | `Backlog` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-010](tickets/CO-010-contractor-ephemeral-hot-desk-ticket-close-access-revocation.md) | Contractor Ephemeral Hot-Desk & Ticket-Close Access Revocation | `Backlog` | `P1` | 3 | `gemini-4-hydrogen-medium` |
| [CO-011](tickets/CO-011-permanent-seat-succession-engine-inherit-archive-selective.md) | Permanent Seat Succession Engine (Inherit / Archive / Selective) | `Backlog` | `P1` | 3 | `gemini-4-hydrogen-medium` |

### Charters & Audit Firm (Lead: Architect)

Machine-enforced role charters, tiered delegation, knock gate/debt ledger, multi-board projections, away staging, and two-person outside audits.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-012](tickets/CO-012-machine-enforced-role-charter-schema-kiro-agents-compiler.md) | Machine-Enforced Role Charter Schema & .kiro -> .agents Compiler | `Backlog` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-013](tickets/CO-013-boss-orchestrator-charter-cheap-tier-decision-helpers-krew-lead.md) | Boss / Orchestrator Charter & Cheap-Tier Decision Helpers (krew-lead Evolution) | `Backlog` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-014](tickets/CO-014-qa-verifier-charter-un-overrulable-veto-invariant-validator-evol.md) | QA Verifier Charter & Un-Overrulable Veto Invariant (validator Evolution) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-015](tickets/CO-015-architect-spec-charter-non-mergeable-prototype-sandbox.md) | Architect / Spec Charter & Non-Mergeable Prototype Sandbox | `Backlog` | `P1` | 3 | `gemini-4-carbon-high` |
| [CO-016](tickets/CO-016-working-department-leads-staff-tiered-delegation-engine.md) | Working Department Leads, Staff & Tiered Delegation Engine | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-017](tickets/CO-017-ceo-knock-gate-budget-debt-ledger-boss-has-a-word-workflow.md) | CEO Knock Gate, Budget/Debt Ledger & 'Boss Has a Word' Workflow | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-018](tickets/CO-018-unified-three-board-projection-engine-roll-up-company-department.md) | Unified Three-Board Projection Engine (Roll-Up, Company & Department Boards) | `Backlog` | `P0` | 3 | `gemini-4-hydrogen-medium` |
| [CO-019](tickets/CO-019-zero-cost-away-staging-exception-based-standup-briefing-generato.md) | Zero-Cost Away Staging & Exception-Based Standup Briefing Generator | `Backlog` | `P1` | 3 | `gemini-4-hydrogen-medium` |
| [CO-020](tickets/CO-020-private-room-ad-hoc-multi-agent-meeting-coordinator.md) | Private Room Ad-Hoc Multi-Agent Meeting Coordinator | `Backlog` | `P2` | 3 | `gemini-4-hydrogen-medium` |
| [CO-021](tickets/CO-021-frozen-sha-ticket-replay-candidate-model-shadow-trial-runner.md) | Frozen-SHA Ticket Replay & Candidate Model Shadow-Trial Runner | `Backlog` | `P1` | 5 | `gemini-4-neon-high` |
| [CO-022](tickets/CO-022-two-person-outside-audit-firm-blind-fresh-eyes-returning-auditor.md) | Two-Person Outside Audit Firm (Blind Fresh-Eyes + Returning Auditor) | `Backlog` | `P1` | 5 | `gemini-4-carbon-high` |

### Daemon & Takeover API (Lead: Backend Lead)

Local HTTP/WebSocket daemon, workstation screen staging, and live FPV takeover/diff-attribution bridge.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-023](tickets/CO-023-office-http-websocket-daemon-kairon-office-serve.md) | Office HTTP + WebSocket Daemon (kairon office serve) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-024](tickets/CO-024-workstation-staged-surface-publisher-preview-proxy.md) | Workstation Staged-Surface Publisher & Preview Proxy | `Backlog` | `P0` | 3 | `gemini-4-hydrogen-medium` |
| [CO-025](tickets/CO-025-explicit-fpv-control-takeover-diff-attribution-behavior-mode-ses.md) | Explicit FPV Control Takeover, Diff Attribution & Behavior-Mode Session Bridge | `Backlog` | `P0` | 8 | `gemini-4-neon-high` |

### Spatial Shell & FPV UI (Lead: Frontend Lead)

WebXR-ready React Three Fiber 3D office, diegetic wall Kanban boards, GTA-style FPV workstation mode, takeover HUD, and CEO office UI.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-026](tickets/CO-026-scaffold-webxr-ready-pc-spatial-shell-web-vite-react-ts-r3f.md) | Scaffold WebXR-Ready PC Spatial Shell (web/ — Vite + React + TS + R3F) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-027](tickets/CO-027-build-office-spatial-layout-commons-clusters-private-rooms-ceo-o.md) | Build Office Spatial Layout: Commons, Clusters, Private Rooms & CEO Office | `Backlog` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-028](tickets/CO-028-in-world-diegetic-wall-kanban-boards-roll-up-company-department.md) | In-World Diegetic Wall Kanban Boards (Roll-Up, Company & Department) | `Backlog` | `P0` | 5 | `gemini-4-hydrogen-high` |
| [CO-029](tickets/CO-029-gta-5-style-sit-down-fpv-workstation-mode-embedded-monaco-previe.md) | GTA 5-Style Sit-Down FPV Workstation Mode & Embedded Monaco/Preview | `Backlog` | `P0` | 8 | `gemini-4-neon-high` |
| [CO-030](tickets/CO-030-live-takeover-hud-zero-friction-watch-narrate-step-away-switcher.md) | Live Takeover HUD & Zero-Friction 'Watch / Narrate / Step Away' Switcher | `Backlog` | `P0` | 5 | `gemini-4-neon-medium` |
| [CO-031](tickets/CO-031-ceo-office-command-suite-open-door-signal-audit-succession-desk.md) | CEO Office Command Suite, Open-Door Signal & Audit/Succession Desk | `Backlog` | `P1` | 5 | `gemini-4-hydrogen-high` |

### QA & Launch Gate (Lead: QA Verifier)

End-to-end lifecycle proof, governance red-team suite, single-command launcher, cold-restart staging verification, and v1 runbook.

| ID | Title | Status | Priority | Pts | Model |
| :--- | :--- | :--- | :--- | ---: | :--- |
| [CO-032](tickets/CO-032-end-to-end-v1-job-lifecycle-proof-boss-tiered-lead-fpv-qa-pass.md) | End-to-End v1 Job Lifecycle Proof (Boss -> Tiered Lead -> FPV -> QA Pass) | `Backlog` | `P0` | 5 | `gemini-4-neon-high` |
| [CO-033](tickets/CO-033-governance-territory-knock-budget-red-team-suite.md) | Governance, Territory & Knock-Budget Red-Team Suite | `Backlog` | `P0` | 5 | `gemini-4-carbon-high` |
| [CO-034](tickets/CO-034-single-command-kairon-office-up-launcher-cold-restart-proof-v1-r.md) | Single-Command kairon office up Launcher, Cold-Restart Proof & v1 Runbook | `Backlog` | `P1` | 3 | `gemini-4-hydrogen-medium` |

## 5. Explicit v2 Non-Goals (Out of Scope for v1)

- Personal Lounge / personal-life space (calendar, shows, web browsing, food-ordering service agents) — explicitly v2 per Dec 21 #13.
- Game Room (board games, multiplayer chess with brother, game engine hosting) — explicitly excluded from first build per Dec 20.
- Native Meta Quest VR build — v1 ships PC-first on WebXR-ready React Three Fiber so scenes reuse directly in v2.
- Bespoke character personalities, avatars, and voice acting — explicitly deferred until role charters and containment are audited per Dec 21 #14.
- Multi-tenant cloud SaaS or pooling personal Antigravity plan quotas across multiple humans — forbidden by Antigravity ToS; solo local use in v1.
