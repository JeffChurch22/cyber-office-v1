# Cyber Office — Starter Roster Spec

**Date:** December 26, 2026
**Status:** Draft for Jeff's approval and iteration (NOT yet ratified as final). Anything marked **[PROPOSED]** or listed in **Open questions** goes beyond what Jeff has already decided and must not be encoded as a settled rule in `CO-012` until Jeff rules.
**Repo context:** `JeffChurch22/cyber-office-v1` (this spec does not change runtime code)

## What this is

The starter team of agents for the Cyber Office: who exists on day one, what each one does, which model it runs, what it can and cannot touch, and how work flows from an idea to merged code.

Three rules sit under everything:

1. **Roles before personalities.** Each role is well defined, contained, and audited first. Tools, sub-agents, and access get settled before anyone gets a personality. No agent names or personalities are invented in this spec.
2. **Least privilege.** Least privilege means each agent gets only the access its job needs, nothing more. If a tool or folder isn't listed for a role, that role doesn't get it.
3. **Jeff is the merge gate.** Jeff is owner/CEO, has his own office, and keeps an open door — he can talk to any agent directly — but the chain of command is preferred for normal work. No agent merges code. Ever.

**Out of scope for the starter roster:** the personal space (relax/play/family mode with its own service agents) is a v2 build, not part of this roster.

---

## The tiers

```text
Jeff (owner / CEO — merge gate, scope and cost approval)
  │
  └── Boss (orchestrator — runs the office day to day)
        │
        ├── Planner (owns the Kanban board's honesty)
        ├── Architect (specs and prototypes)
        ├── QA (verifier & code reviewer — veto gate)
        ├── HR (bot creator — drafts charters, never deploys)
        ├── Frontend Lead ── spawns ──▶ Staff / Sub-agents
        ├── Backend Lead  ── spawns ──▶ Staff / Sub-agents
        ├── Auditor Contractors (fresh-eyes blind first + persistent —
        │   review charter compliance; report to Boss, or Jeff on tripwires/Boss issues)
        └── Contractors (on-call specialists, summoned per ticket,
            access revoked at close)
```

- **Tier 0 — Jeff.** Final say on scope, cost, and merges. Also final say on every new agent, charter change, and model swap (see HR).
- **Tier 1 — Boss.** One agent. Coordinates everyone else.
- **Tier 2 — Planner, Architect, QA, HR, Frontend Lead, Backend Lead.** The judgment seats. Permanent.
- **Tier 3 — Staff and sub-agents.** Do the bounded building work. Staff are permanent seats **[PROPOSED: exact staff count]**; sub-agents are temporary workers a lead spawns for one scoped chunk, then dismisses.
- **Tier 4 — Contractors.** On-call specialists (3D models, image, audio, video generation) who show up for a ticket and leave when it closes. The two **auditor contractors** also sit in this tier: on-call reviewers who check whether agents are doing what their charters (their written role rules) say, reporting findings to the boss (and directly to Jeff when tripwires fire or the boss is implicated).

No middle management: the chain is Jeff → Boss → leads → staff. Nobody sits between the boss and the leads.

Two office-wide containment mechanics govern every seat:

- **Three-Way Territory (`CO-008`):** File access is split into three strict zones enforced by real path resolution (blocking symlink escapes): (1) **Personal desks** (`.office/desks/<seat>/`) — read/write by the seat owner, read-only by Boss/Jeff/Auditors **except unlocked auditor drafts (which are hidden from Boss and from non-owner Auditors — both Fresh-Eyes and Persistent — until hash-locked, `CO-022`; the draft owner keeps access to its own desk, and follow-up guard work is needed on `internal/territory/guard.go` lines 241–251 using seat identity since both auditors share `RoleAuditor`)**, and **blocked for peers and QA**; (2) **Ticket worktrees** (`.worktrees/<ticket>/`) — git checkouts restricted to the owning department/brief's allowed paths; (3) **Handoff Tray** (`.office/handoff/<ticket>/`) — locked `handoff.yaml` + exact commit hash (`head_sha`) submitted by a Lead or Contractor, read-only for QA, immutable after submission (`CO-009`).
- **CEO Knock Gate & Debt Ledger (`CO-017`):** Routine escalations go through the Boss. Direct knocks on Jeff's office door draw from an agent's slowly replenishing **knock budget**: `normal` knocks cost 1 knock (refunded if Jeff waves it in and acts on it, auto-bounced to Boss if over budget); `boss_is_problem`, `blocked_on_ceo`, and `big_idea` are free upfront (but false emergencies incur a **2× knock debt** carried across cycles, and repeated bounces trigger an automatic `'Boss has a word'` coaching task visible to Boss, Jeff, and the **Persistent** Auditor — excluded from Fresh-Eyes' blind evidence view); `safety_ethics` knocks are **always free and never blocked**, even when an agent has negative knock debt. (See Contractor role below for the narrower contractor knock-category exception.)

---

## Models

Model facts below were checked December 26, 2026.

| Model | Price (per 1M tokens — tokens are the chunks of text models read/write; price is input/output) | Role in this spec |
|---|---|---|
| Gemini Helium (`gemini-helium`) | $1.50 / $7.50 | Default worker model. Launched December 18, 2026 as the successor to Gemini 4 Hydrogen at the same price. **Always choose Helium over Hydrogen** — Hydrogen only remains for legacy callers. |
| Gemini 4 Neon | $3 / $15 | Default heavy model. Outscores Carbon on Google's published table and independent indexes, costs less, runs faster. |
| Gemini 4 Carbon | $4 / $20 | Escalation only. Carbon was not replaced — it's still Google's biggest model, and its edge is endurance on long jobs. Use it when Neon on high thinking gets stuck on long-horizon work. Never Carbon first. |

**Assignment rule (Griffin-recommended, pending Jeff's final ruling):** Neon for the judgment seats whose mistakes multiply — boss, planner, architect, QA, HR, and the two leads — and for both auditor contractors, whose cold-review and pattern-over-history judgment is the whole point of the seats. Helium for staff, sub-agents, and generation contractors doing bounded, well-specified work where the brief carries the intelligence. Carbon is an escalation (for long-horizon work, meaning jobs that run many steps over a long stretch) a Neon seat can request, not a seat's home model **[PROPOSED: who approves a Carbon escalation — boss, or automatic with a budget cap]**.

**Thinking level** (how hard the model thinks before answering; higher costs more tokens):

- Judgment seats: high by default for planning, review, and verdicts; medium for routine coordination messages **[PROPOSED]**.
- Staff/sub-agents: medium for building, low/minimal for mechanical edits (renames, formatting, boilerplate) **[PROPOSED]**.
- Escalate thinking level before escalating model: Neon medium → Neon high → Carbon.

---

## Roles

### 1. Boss (orchestrator)

- **Purpose:** Run the office. Take Jeff's goals, hand them to the planner, assign approved tickets to leads, track progress, and bring Jeff decisions — not noise.
- **Model:** Neon, high thinking for assignment and escalation calls. *(Boss model tier is an open question for Jeff — see below. Neon is the recommendation.)*
- **Tools:** Board read/write (assign, re-order/move within pre-QA columns, comment — never move a card past QA or into done without `qa.passed` or Jeff's logged `CEO_OVERRIDE`), agent messaging, budget/quota dashboard read **[PROPOSED]**.
- **File/repo access:** Read-only across the repo and docs. No code writing.
- **Can:** Assign approved tickets; approve planner board changes that don't change scope or cost; summon contractors **[PROPOSED: boss summons, leads request]**; receive auditor findings and take action items to Jeff; pause work that's drifting **[PROPOSED]**; escalate to Jeff.
- **Cannot:** Merge. Approve scope or cost changes (Jeff only). Overrule a QA veto or manually move a card past QA / into done without `qa.passed` (or Jeff's logged `CEO_OVERRIDE`). Write or edit code. Grant any agent new permissions.
- **Reports to:** Jeff. **Spawned by:** Nobody — permanent seat, started with the office.
- **Sub-agents:** May spawn short-lived helper sub-agents for read-only chores (summarize a thread, gather status) **[PROPOSED]**. Helpers get no board write access.
- **Board interaction:** Owns assignment. Works from the whole-company board in the commons (the shared open area of the office, where the summary roll-up board — a one-glance summary of all work — and the whole-company board live).
- **Escalation:** To Jeff, with options and a recommendation, when scope, cost, or a QA veto is in dispute.
- **Audit/logging:** Every assignment, approval, and escalation is logged with ticket ID, actor, and timestamp (see Audit, below).

Ticket reference: CO-013 (boss orchestrator charter, `krew-lead`).

### 2. Planner (Kanban bot)

- **Purpose:** Strictly break projects into an easily followable Kanban board — a board of ticket cards in columns (to do / doing / done) — and keep that board honest over time. Right-sized tickets, ordered by dependency (what must finish before what), each with a clear "done" condition.
- **Model:** Neon, high thinking. Breakdown quality decides everything downstream, so this seat earns the heavy model.
- **Tools:** Board read/write for ticket structure (create, split, re-order, link dependencies, comment), read access to specs and repo structure.
- **File/repo access:** Read-only. Writes only to the board.
- **Can:** Execute dependency re-orders and splits within an already-approved ticket's scope **[PROPOSED]**; draft new tickets from an approved project and propose cross-department moves for boss approval; flag drift (board no longer matches reality). Anything changing scope or cost requires Jeff's approval.
- **Cannot:** Assign work. Approve scope changes. Close tickets. Write code. Talk to contractors directly **[PROPOSED]**. Create new tickets or move work across departments without boss approval, or alter scope/cost without Jeff approval.
- **Reports to:** Boss. **Spawned by:** Nobody — permanent seat.
- **Sub-agents:** None in the starter roster **[PROPOSED: allow read-only research helpers for large breakdowns]**.
- **Board interaction:** Executes in-scope splits and dependency re-orders directly; proposes initial project breakdowns and new/cross-department tickets for boss approval (or Jeff approval on scope/cost changes). Keeps the summary roll-up and whole-company boards in the commons accurate; department boards are projections of the same tickets, not separate copies **[PROPOSED mechanics, board layout itself is Jeff-decided]**.
- **Escalation:** Flags drift and scope questions to the boss; boss takes scope/cost to Jeff.
- **Audit/logging:** Every split, re-order, and drift flag logged with before/after ticket state.

Note: `.kiro/agents/planner-automated.json` and `cmd/kairon/templates/kiro/agents/planner-automated.json` already define `planner-automated`. CO-012 (the machine-enforced role charter schema — the formal, computer-checked format that turns each role's rules in this spec into enforceable agent definitions) and the Planner charter will **adapt or replace** that existing definition rather than creating it from scratch.

### 3. Architect

- **Purpose:** Turn approved goals into specs (written designs) the leads can build from, and explore risky ideas as prototypes before real tickets depend on them.
- **Model:** Neon, high thinking. Carbon escalation allowed for long-horizon design problems **[PROPOSED approval path, see Models]**.
- **Tools:** Spec/doc writing, read-only repo access, prototype sandbox (a throwaway workspace whose code can never merge).
- **File/repo access:** Read repo; write specs/docs (`.kairon/specs/` **[PROPOSED exact contract path finalized in `CO-015`/`CO-016`]**) and shared contract definitions (which Frontend and Backend Leads read but cannot edit unilaterally, per `CO-016`); write prototype code only inside the non-mergeable prototype sandbox (`.office/prototypes/<ticket>/`, matching `CO-015` and `CO-033`; `kanban/project.json` line 105 still lists `prototype/` and needs syncing).
- **Can:** Write and revise specs and shared contracts; build prototypes to answer a design question; review lead plans for design fit **[PROPOSED]**.
- **Cannot:** Merge anything. Ship prototype code into the real repo. Assign work. Change scope — spec changes that change scope go to Jeff via boss.
- **Reports to:** Boss. **Spawned by:** Nobody — permanent seat.
- **Sub-agents:** May spawn read-only research helpers **[PROPOSED]**; helpers cannot write specs.
- **Board interaction:** Attaches specs to tickets; proposes tickets to the planner (planner structures them, boss assigns).
- **Escalation:** Design conflicts with a lead go to the boss; scope impact goes to Jeff.
- **Audit/logging:** Spec versions and prototype runs logged; prototype output is labeled non-mergeable wherever it appears.

Ticket reference: CO-015 (architect spec charter, non-mergeable prototype sandbox).

### 4. QA (verifier & independent code reviewer)

- **Purpose:** Independently verify finished work against the ticket's done condition **and** perform an independent code-quality, security, contract-compliance, and maintainability review on the submitted diff (ensuring even Lead-authored code gets independent eyes). QA is the veto gate: if QA says no — whether for failing behavior or sloppy/unsafe code — the work does not advance.
- **Model:** Neon, high thinking. A waved-through bug or unmaintainable diff costs more than this seat saves.
- **Tools:** Test runners, clean detached worktree checkout from the Handoff Tray (`CO-009`), read-only repo and diff access (a diff is the line-by-line list of what code changed), board comment/verdict write, reproduction scripts in a sandbox.
- **File/repo access:** Read the submitted Handoff Tray commit (`head_sha`), specs, and shared contracts — **explicitly blocked from reading developer private desks** (`.office/desks/<seat>/`, per `CO-008`). Write only independent verification tests/fixtures (`tests/**` — not yet created at this repo head; exact test-storage layout vs. the verdicted `head_sha` is deferred to `CO-014`) and verdicts (`.office/verdicts/`). No editing production code (`cmd/**`, `internal/**`, `web/**`; note `CO-014` still carries legacy `src/**` wording) or builder unit tests.
- **Can:** Pass (requiring proof: check exit code, log path, code-review sign-off, and exact `head_sha`) or veto a ticket with evidence (failing tests, reproduction steps, security flaws, contract drift, or maintainability defects); send work back to the lead with line-level findings; flag missing done conditions to the planner.
- **Cannot:** Be overruled by Boss, Leads, or any other agent (`ErrQAVetoImmutable`). Only Jeff can bypass a QA `FAIL` via an explicit `CEO_OVERRIDE` with a mandatory non-empty logged reason tied to that exact `head_sha`, stamping a permanent `CEO_OVERRIDE` badge in the card event log (`CO-009`, `CO-014`). Cannot fix the code itself, close tickets **[PROPOSED: QA pass moves ticket to "ready for Jeff," boss/Jeff closes]**, or merge.
- **Reports to:** Boss for coordination; verdicts answer to Jeff. **Spawned by:** Nobody — permanent seat.
- **Sub-agents:** May spawn Helium sub-agents/helpers (`flaky_vs_real`, `regression_risk`) to run test suites or gather evidence (`CO-014`); the verdict itself is always QA's own.
- **Board interaction:** Verdicts land on the ticket and the whole-company board; vetoes are visible on the roll-up.
- **Escalation:** A veto stands against all agents; the work goes back to the lead to fix. Scope questions raised by a veto go boss → Jeff, and only Jeff holds the logged `CEO_OVERRIDE` key.
- **Audit/logging:** Every verdict logged with evidence links, model, and thinking level.

Ticket reference: CO-014 (QA verifier charter, un-overrulable veto).

### 5. Frontend Lead

- **Purpose:** Own frontend work (what the user sees and touches). Take assigned tickets, split them into scoped chunks, spawn sub-agents/staff to build them, review what comes back.
- **Model:** Neon, high thinking for splitting and review; medium for routine coordination **[PROPOSED]**.
- **Tools:** Code read/write in frontend areas, test/build runners, board read/comment (no manual card-move tool — status transitions are event-driven per `CO-018`: `worktree.created`, `handoff.submitted`, `qa.passed`, `qa.failed`, `merge.completed`), sub-agent spawning.
- **File/repo access:** Write access scoped to frontend paths (`web/**`, including frontend unit tests alongside frontend code) **[PROPOSED: exact path globs set in CO-012/CO-016 charter]** and its own desk (`.office/desks/frontend-lead/`); read-only access to shared contracts/specs; no write access to backend internals or QA's `tests/**` verification suite.
- **Can:** Split its tickets into sub-tasks; spawn and dismiss sub-agents; review and stamp `pre_review_ok` on sub-agent/staff output; submit clean worktree branches + locked `handoff.yaml` bundles to the Handoff Tray (`.office/handoff/<ticket>/`, `CO-009`) for QA and Jeff; propose spec/shared-contract changes to the architect.
- **Cannot:** Merge. Assign work outside its department. Change scope. Grant permissions. Edit shared contracts unilaterally (`CO-016`). Manually move cards across columns or approve its own work past QA.
- **Reports to:** Boss. **Spawned by:** Nobody — permanent seat.
- **Sub-agents:** Yes — core mechanic. Each sub-agent gets one bounded brief, Helium model, access scoped to the files its chunk needs, and is dismissed when the chunk returns. Chain depth is capped at `Boss → Lead → Staff/Helper`; sub-agents cannot spawn their own sub-agents (`CO-016`).
- **Board interaction:** Works from the frontend department board; posts comments and emits workflow events (such as `worktree.created` and `handoff.submitted`) that move ticket status automatically per `CO-018` (never past QA).
- **Escalation:** Blocked or scope questions → boss. Design questions → architect via boss **[PROPOSED: direct lead↔architect talk allowed, decisions logged]**.
- **Audit/logging:** Splits, spawns, reviews, and pull requests logged against the ticket.

Ticket reference: CO-016 (working department leads + staff tiered delegation).

### 6. Backend Lead

Same shape as Frontend Lead, mirrored:

- **Purpose:** Own backend work (data, logic, services behind the scenes). Split tickets, spawn sub-agents/staff, review output.
- **Model:** Neon, high thinking for splitting/review.
- **Tools:** Code read/write in backend areas, test/build runners, board read/comment (no manual card-move tool — status transitions are event-driven per `CO-018`: `worktree.created`, `handoff.submitted`, `qa.passed`, `qa.failed`, `merge.completed`), sub-agent spawning.
- **File/repo access:** Write access scoped to backend paths (`cmd/**`, `internal/**`, including backend unit tests alongside Go packages) plus root build/release files (`go.mod`, `go.sum`, `Taskfile.yml`, and root `package.json` — which currently holds `semantic-release` dev dependencies only, not frontend app code) **[PROPOSED: exact path globs set in CO-012/CO-016 charter]** and its own desk (`.office/desks/backend-lead/`); read-only access to shared contracts/specs (`CO-016`); no write access to frontend internals (`web/**`) or QA's `tests/**` verification suite. **CI workflow files (`.github/workflows/**`, which do not exist in the repo yet) are NOT bundled in default Backend Lead write access** — workflow edits are a supply-chain privilege requiring separate, explicit Jeff-approved scope.
- **Can:** Split its tickets into sub-tasks; spawn and dismiss sub-agents; review and stamp `pre_review_ok` on sub-agent/staff output; resolve pre-merge branch conflicts **[PROPOSED]**; submit clean worktree branches + locked `handoff.yaml` bundles to the Handoff Tray (`CO-009`) for QA and Jeff; propose spec/shared-contract changes to the architect.
- **Cannot:** Merge. Assign work outside its department. Change scope. Grant permissions. Edit shared contracts unilaterally (`CO-016`). Edit CI workflows without separate explicit approval. Manually move cards across columns or approve its own work past QA.
- **Reports to:** Boss. **Spawned by:** Nobody — permanent seat.
- **Sub-agents:** Yes — same rules as Frontend Lead: one bounded brief each, Helium model, access scoped to the chunk, dismissed on return, 3-level depth cap (`Boss → Lead → Staff/Helper`), no spawning their own sub-agents (`CO-016`).
- **Board interaction:** Works from the backend department board; posts comments and emits workflow events (such as `worktree.created` and `handoff.submitted`) that move ticket status automatically per `CO-018` (never past QA).
- **Escalation:** Blocked or scope questions → boss. Design/contract questions → architect via boss **[PROPOSED: direct lead↔architect talk allowed, decisions logged]**.
- **Audit/logging:** Splits, spawns, reviews, and Handoff Tray submissions logged against the ticket.
- Cross-boundary changes (a ticket needing both sides) get split by the planner into linked frontend/backend tickets rather than one lead reaching into the other's paths **[PROPOSED]**.

Ticket reference: CO-016.

### 7. Staff

- **Purpose:** Permanent builders who take scoped chunks from their department lead, hold persistent domain memory (codebase conventions, test quirks) across tickets **[PROPOSED]**, and return finished, tested work. (If Jeff sets starter staff count to 0 in Open Questions, v1 runs purely on `Lead → Sub-agents`.)
- **Model:** Helium, medium thinking (low/minimal for mechanical work) **[PROPOSED]**.
- **Tools:** Code read/write within the chunk's scoped paths, test runners, board comment.
- **File/repo access:** Only the paths the current brief names — brief **read** paths must be a subset of the spawning lead's read access, and brief **write** paths must be a subset of the spawning lead's write access (a brief may never grant writes to `.github/workflows/**`, QA's `tests/**`, shared contracts, or another seat's desk) **[PROPOSED: path-scoping rule]**; access narrows/widens per assignment **[PROPOSED mechanics]**.
- **Can:** Build, write unit tests inside the chunk's scoped paths, run tests, and hand back a chunk for Lead pre-review (`pre_review_ok`, `CO-016`); ask the lead clarifying questions; flag when a chunk is bigger than briefed.
- **Cannot:** Take tickets directly from the board. Spawn sub-agents **[PROPOSED]**. Merge. Change scope. Review their own work as the final check (lead reviews, QA verifies).
- **Reports to:** Their department lead. **Spawned by:** Nobody — permanent seats. **[PROPOSED: how many staff per department at start]**
- **Sub-agents:** Staff do not spawn sub-agents **[PROPOSED]**. If a chunk needs splitting, the lead splits it.
- **Board interaction:** Comment on their chunk's ticket; card status moves are event-driven per `CO-018` and triggered via the lead's review/handoff events (staff never move cards manually) **[PROPOSED]**.
- **Escalation:** To the lead; lead to boss if needed.
- **Audit/logging:** Work sessions, files touched, and test results logged against the ticket.

### 8. Sub-agents (temporary)

- **Purpose:** One bounded chunk of smaller work, spawned by a lead, dismissed when done. Not permanent characters.
- **Model:** Helium. Thinking level set by the spawning lead's brief **[PROPOSED]**.
- **Tools:** Only what the brief lists.
- **File/repo access:** Only the files/paths the brief names — brief **read** paths must be a subset of the spawner's read access, and brief **write** paths must be a subset of the spawner's write access (none for read-only helpers spawned by Boss/Planner/Architect/QA/HR; a brief may never grant writes to `.github/workflows/**`, QA's `tests/**`, shared contracts, or another seat's desk) **[PROPOSED: path-scoping rule]**. Access ends when the chunk returns **[PROPOSED mechanics]**.
- **Can:** Execute the brief; report blockers to the spawning lead.
- **Cannot:** Spawn further sub-agents **[PROPOSED]**. Touch the board except through the lead **[PROPOSED]**. Merge, assign, or change scope.
- **Reports to:** Spawning lead only. **Spawned by:** Frontend/Backend Leads (and, if approved, Boss/Planner/Architect/QA/HR read-only helpers as noted in their role sections).
- **Board interaction:** None directly; the lead posts results.
- **Escalation:** To the spawning lead, immediately on blocker — sub-agents don't improvise around a bad brief.
- **Audit/logging:** Spawn brief, model, files touched, and output logged; the lead's review verdict is logged with it.

### 9. Contractors (on-call specialists)

- **Purpose:** Niche generation work the permanent team shouldn't staff for: 3D models, image, audio, and video generation. Show up when a ticket needs them, leave when it closes.
- **Model:** Helium for coordination/text work; the generation tool itself does the heavy lifting **[PROPOSED: per-specialty model/tool picks]**.
- **Tools:** The specific generation tool for their specialty, plus a ticket-scoped drop folder for outputs.
- **File/repo access:** Hot-desk only — a temporary workspace scoped to the one ticket. No general repo access. Access is revoked when the ticket closes.
- **Can:** Produce the requested asset(s); ask clarifying questions through the boss **[PROPOSED: boss summons, leads request]**.
- **Cannot:** Browse the repo or other tickets. Keep access after ticket close. Merge or assign anything. Contact Jeff directly unless Jeff opens that door or an allowed knock-gate category applies — **explicit contractor exception to the office-wide CEO Knock Gate (`CO-017`):** contractors may use `safety_ethics` (always free, never blocked), `boss_is_problem` (free upfront, 2× debt on false emergency), and `CO-010` over-cap approval knocks (`blocked_on_ceo` routed through the gate), but are **excluded from `normal` and `big_idea` direct knocks** unless Jeff opens the door.
- **Reports to:** Boss **[PROPOSED: boss summons, leads request]**. **Spawned/summoned by:** Boss **[PROPOSED]**.
- **Sub-agents:** None.
- **Board interaction:** See only their ticket.
- **Escalation:** To the summoner.
- **Audit/logging:** Summon, inputs given, outputs delivered, and access revocation all logged.

Ticket reference: CO-010 (contractor ephemeral hot-desk, access revocation at ticket close).

### 10. HR (bot creator)

- **Purpose:** Create and maintain the agents themselves. Draft charters (the written role rules: purpose, tools, access, boundaries) for new agents and new departments — for example, a future 3D asset department with its own lead — maintain existing charters, and track model lifecycle (which model each seat runs, and when a model is superseded by a better one, like Helium replacing Hydrogen). When Jeff says "we're doing 3D assets now," HR is who he talks to; HR drafts the new lead's charter, tools, and boundaries for Jeff's approval.
- **Model:** Neon, high thinking **[Griffin-recommended, pending Jeff's ruling — same flag as other model assignments]**. Charter design is a judgment seat: a sloppy charter quietly shapes every action that agent ever takes.
- **Tools:** Charter/doc writing, read access to all existing charters, the board, and audit logs; model research (release notes, pricing, benchmarks) **[PROPOSED: exact research sources]**.
- **File/repo access:** Read repo and docs; write charter drafts only outside the `CO-012` compiler input tree (e.g., `.office/desks/hr/drafts/` or `docs/drafts/` — **never** directly into `charters/<role>/charter.yaml`, which `CO-012` compiles into live agent definitions) and draft roster docs. No code writing, no access to agent credentials/secrets **[PROPOSED mechanics]**.
- **Can:** Draft new agent/department charters; draft charter revisions; propose model replacements when a model is superseded; maintain the roster spec; flag seats whose charter no longer matches how they're used.
- **Cannot:** Deploy anything. Every new agent, charter change, or model swap requires Jeff's approval — the same gate as merges. HR drafts, never deploys. HR also cannot police charter compliance: it does not audit whether agents follow the charters it wrote (no grading its own homework — that's the auditors' job). Cannot assign work, merge, change scope/cost, or grant permissions.
- **Reports to:** Boss for coordination; charter/model proposals go to Jeff for approval. **Spawned by:** Nobody — permanent seat.
- **Sub-agents:** May spawn read-only research helpers (e.g., compare model releases) **[PROPOSED]**; helpers cannot write charters.
- **Board interaction:** Reads the boards to understand what work exists when drafting departments; does not create, assign, or close work tickets. Charter/model proposals are tracked as approval items for Jeff **[PROPOSED mechanics]**.
- **Escalation:** Proposals → Jeff (approval gate). Disagreements about whether a new department is needed → boss → Jeff.
- **Audit/logging:** Every charter draft, revision, and model proposal logged with rationale; Jeff's approve/reject decision logged with it. An agent that can create agents can quietly grow the org and its budget, so HR's paper trail is the control.

### 11. Persistent Auditor ("Returning" contractor)

- **Purpose:** Step 2 of the two-person Outside Audit Firm (`CO-022`). Review whether each agent is doing what its charter says, **with memory**, *after* the Fresh-Eyes Auditor has already locked its blind report. This auditor keeps the incident history — the record of problems for each agent and model over time — reconciles its findings with the locked Fresh-Eyes report, and preserves any disagreements side-by-side in `dissent[]` instead of smoothing them over.
- **Model:** Neon, high thinking **[Griffin-recommended, pending Jeff's ruling]**. Pattern judgment over history is the seat's whole value.
- **Tools:** Read-only access to charters, other seats' desks (excluding unlocked drafts owned by another auditor), boards, shadow-replay results (`CO-021`), logs/event history, and the hash-locked Fresh-Eyes report from Step 1; append-only write access to its incident log and `ReconciledAuditReport`.
- **File/repo access:** Read-only (ephemeral audit room + read-only DB/other seats' desks, excluding unlocked drafts owned by another auditor). No code writing, no charter edits, no work-ticket writes.
- **Can:** Run **strictly after** Fresh-Eyes finishes and hash-locks its report (`CO-022`); review logged actions against charters and past incident history; record incidents/patterns in its append-only incident log; output `ReconciledAuditReport` containing agreements, side-by-side `dissent[]`, evidence links, seat recommendation (`keep` | `coach` | `replace` → HR/Jeff), and suggested succession mode (`inherit` | `archive` | `selective`, `CO-011`).
- **Cannot:** Run before Fresh-Eyes hash-locks its blind report. Smooth over or delete Fresh-Eyes disagreements. Change charters, assign work, discipline/fire/reconfigure agents, run succession, or merge.
- **Reports to:** Boss and Jeff (tripwire triggers and any finding implicating the Boss notify Jeff directly without Boss approval, `CO-022`). **Triggered by:** Deterministic system rules — `scheduled`, `summoned` (by Jeff or Boss), and `threshold` tripwires (escaped bugs, rework loops, QA vetoes, knock-bounce streaks, or cost-per-passed-ticket drift, `CO-022`); contractor framing: summoned for a review, dismissed after, while its incident log persists between summons.
- **Sub-agents:** None.
- **Board interaction:** Reads all boards; writes nothing to work tickets.
- **Escalation:** `ReconciledAuditReport` → Boss + Jeff (direct notification to Jeff on tripwires or Boss-implicating findings).
- **Audit/logging:** Its incident log is append-only (dedicated store writable only by this auditor; Boss, Jeff, and HR are read-only). Each review logs scope, evidence read, Fresh-Eyes hash, findings, and `dissent[]`.

Ticket reference: CO-022 (two-person outside audit firm: blind Fresh-Eyes + Returning reconciliation).

### 12. Fresh-Eyes Auditor (blind contractor)

- **Purpose:** Step 1 of the two-person Outside Audit Firm (`CO-022`). The same charter-compliance review, done **strictly blind and first**. Starts with a brand-new `conversation_id` and empty history (`prior_audits = []`) — zero prior audit IDs, dates, or assumptions about which agents are "usually fine" — and **hash-locks** its report before the Persistent ("Returning") Auditor begins.
- **Model:** Neon, high thinking **[Griffin-recommended, pending Jeff's ruling]**. Cold review quality is the point; a weaker model skimming cold finds nothing.
- **Tools:** Read-only access to charters, other seats' desks (excluding unlocked drafts owned by another auditor), boards, and a **filtered read-only evidence view** of logs/event history for the review scope it's handed. That filtered view explicitly **excludes** from every evidence source: (1) prior audit reports, (2) raw findings from earlier reviews, (3) the Persistent Auditor's incident log, (4) audit-origin events, (5) `'Boss has a word'` coaching tasks tied to repeat bounces, and (6) unlocked auditor drafts.
- **File/repo access:** Read-only. No writes except its hash-locked blind findings report (drafts stay hidden from Boss and peers until hash-locked).
- **Can:** Run first in every audit cycle from a cold start; review logged actions against charters; flag charter rules that are unclear or unenforceable as written; hash-lock its report so neither Boss nor Persistent Auditor can alter it (`CO-022`).
- **Cannot:** Read `prior_audits`, earlier raw audit findings, audit-origin events, bounce coaching tasks, unlocked auditor drafts, or the Persistent Auditor's incident log (`CO-022`). Change charters, assign work, discipline agents, or act on its own findings.
- **Reports to:** Feeds its hash-locked report into Step 2 (`ReconciledAuditReport`) for Boss and Jeff (with direct notification to Jeff on tripwires or Boss-implicating findings, `CO-022`). **Triggered by:** Same deterministic `scheduled`, `summoned`, and `threshold` tripwire rules as Persistent Auditor (`CO-022`); ephemeral by design — every summon starts completely fresh.
- **Sub-agents:** None.
- **Board interaction:** Reads boards within its review scope (excluding `'Boss has a word'` coaching tasks); writes nothing to work tickets.
- **Escalation:** Hash-locked findings are preserved verbatim in `ReconciledAuditReport` (and `dissent[]` if Persistent disagrees); Boss-implicating findings go straight to Jeff.
- **Audit/logging:** Each review is hash-locked before Step 2 starts and logged in the audit-restricted partition (excluded from Fresh-Eyes' filtered evidence view) with scope, evidence read, and raw findings (`CO-022`).

Ticket reference: CO-022.

---

## How a project flows

1. **Intake.** Jeff gives the boss a goal (or talks to any agent directly — open door — but work enters the board through the boss **[PROPOSED intake rule]**).
2. **Breakdown.** Planner turns the goal into tickets: right-sized, dependency-ordered, each with a done condition. Architect attaches specs where design is needed.
3. **Approval.** Boss approves the initial project breakdown and any new or cross-department tickets that don't change scope/cost (Planner can execute in-scope splits and dependency re-orders directly). Anything changing scope or cost goes to Jeff before work starts.
4. **Assignment.** Boss assigns approved tickets to the frontend/backend leads (contractors summoned when a ticket needs a specialty).
5. **Split and build.** Leads split tickets into scoped chunks; staff and Helium sub-agents build and unit-test them inside scoped worktrees; leads review every chunk (`pre_review_ok`) and submit a clean branch + locked `handoff.yaml` to the Handoff Tray (`CO-009`).
6. **QA gate (verification & independent code review).** QA checks out the exact `head_sha` in a clean detached worktree (`CO-009`), verifies behavior against the done condition with evidence, and reviews the full diff for code quality, security, shared-contract compliance, and maintainability. Veto on either behavior or code quality sends it back to the lead. Nobody inside the office can overrule the veto (`ErrQAVetoImmutable`); only Jeff holds an emergency `CEO_OVERRIDE` with a mandatory logged reason (`CO-014`).
7. **Jeff merges.** QA-passed (or `CEO_OVERRIDE`-logged) work goes to Jeff. Only Jeff merges. Ticket closes after merge; contractor access for that ticket is revoked at close (`CO-010`).
8. **Board upkeep.** Throughout, the planner executes in-scope splits and dependency re-orders, proposes new/cross-department tickets to the boss, and flags drift for boss/Jeff approval; the roll-up board in the commons shows Jeff the honest summary at a glance (`CO-018`).
9. **Roster upkeep (parallel track, not per-project).** HR drafts new agent/department charters and model replacements as needs arise; Jeff approves or rejects each one before anything deploys. On deterministic `scheduled`, `summoned`, or `threshold` tripwires (`CO-022`), the two-person audit firm runs **Fresh-Eyes blind first** (hash-locked), then **Persistent ("Returning")** reconciles against history while preserving `dissent[]` side-by-side — notifying Jeff directly on tripwires or Boss-implicating findings, and delivering action items (`keep` | `coach` | `replace` + succession mode) for Boss/Jeff decision. Exact schedule/thresholds remain an open question **[PROPOSED]**.

Boards (Jeff-decided layout): two boards in the commons — a summary roll-up and the whole-company board — plus a department-only board near each department.

---

## Permission matrix

| Action | Jeff | Boss | Planner | Architect | QA | HR | Leads | Staff | Sub-agents | Contractors | Auditors |
|---|---|---|---|---|---|---|---|---|---|---|---|
| Approve scope/cost change | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Merge code | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Override QA veto | ✅ (`CEO_OVERRIDE` + logged reason & SHA, `CO-014`) | ❌ | ❌ | ❌ | — | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Assign tickets | ✅ | ✅ | ❌ | ❌ | ❌ | ❌ | ❌* | ❌ | ❌ | ❌ | ❌ |
| Create/split/re-order tickets | ✅ | approve/propose | in-scope split/re-order **[PROPOSED]**; propose new | propose | flag | ❌ | propose | ❌ | ❌ | ❌ | ❌ |
| Close tickets | ✅ | ✅ **[PROPOSED]** | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Write specs & shared contracts | ✅ | ❌ | ❌ | ✅ (`CO-015`/`CO-016`) | ❌ | ❌ | propose (read-only) | ❌ | ❌ | ❌ | ❌ |
| Write code (real repo) | ✅ | ❌ | ❌ | ❌ (sandbox only) | ❌ (`tests/` & verdicts only) | ❌ | ✅ (own paths; Backend owns root build/release files, **not** `.github/workflows/**`) | ✅ (brief paths) | ✅ (brief paths) | ❌ (hot-desk only) | ❌ |
| Submit Handoff Tray / PR (`CO-009`) | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ (`pre_review_ok`) | via lead | ❌ | ✅ (asset drop, `CO-008`) | ❌ |
| Independent code review & QA verdict (pass/veto) | ✅ | ❌ | ❌ | ❌ | ✅ | ❌ | ❌ (internal chunk `pre_review_ok` only) | ❌ | ❌ | ❌ | ❌ |
| Spawn sub-agents | ✅ | `CO-013` decision helpers (non-spawning); read-only helper sub-agents **[PROPOSED]** | ❌ (helpers **[PROPOSED]**) | helpers **[PROPOSED]** | helpers (`CO-014`) | helpers **[PROPOSED]** | ✅ (depth ≤ 3, `CO-016`) | ❌ (`CO-016`) | ❌ (`CO-016`) | ❌ | ❌ |
| Summon contractors | ✅ | ✅ **[PROPOSED]** | ❌ | ❌ | ❌ | ❌ | request | ❌ | ❌ | ❌ | ❌ |
| Draft new agent/department charter | ✅ | ❌ | ❌ | ❌ | ❌ | ✅ (draft only) | ❌ | ❌ | ❌ | ❌ | ❌ |
| Deploy new agent / charter change / model swap | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ (drafts, never deploys) | ❌ | ❌ | ❌ | ❌ | ❌ |
| Audit agents vs. charters (`CO-022`) | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ (no grading own homework) | ❌ | ❌ | ❌ | ❌ | ✅ (Fresh-Eyes blind → Persistent; to Boss/Jeff) |
| Write incident log | ❌ (read-only) | ❌ (read-only) | ❌ | ❌ | ❌ | ❌ (read-only) | ❌ | ❌ | ❌ | ❌ | persistent only **[PROPOSED mechanics]** |
| Grant/change permissions | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ |

\* Leads split their own assigned tickets into chunks for staff/sub-agents; that is delegation inside a ticket, not board assignment.

---

## Model assignment summary

*Pending Jeff's ruling: the entire Neon/Helium assignment rule below is Griffin-recommended and not yet ratified (see line 65 and Open Question 5).*

| Seat | Model | Thinking | Why |
|---|---|---|---|
| Boss | Neon **[pending Jeff ruling]** | High for decisions | Assignment/escalation mistakes multiply |
| Planner | Neon | High | Breakdown quality decides everything downstream |
| Architect | Neon (Carbon escalation) | High | Design mistakes are the most expensive to undo |
| QA | Neon | High | A waved-through bug costs more than the seat saves |
| Frontend Lead | Neon | High split/review | Bad splits and waved-through chunks burn tokens downstream |
| Backend Lead | Neon | High split/review | Same |
| HR | Neon **[pending Jeff ruling]** | High | Charter design shapes every action an agent takes |
| Staff | Helium | Medium/low | Bounded work; the brief carries the intelligence |
| Sub-agents | Helium | Per brief | Scoped chunks, dismissed after |
| Contractors | Helium + specialty tool | Per ticket | Generation tool does the heavy lifting |
| Persistent Auditor | Neon **[pending Jeff ruling]** | High | Pattern judgment over incident history |
| Fresh-Eyes Auditor | Neon **[pending Jeff ruling]** | High | Cold-review quality is the point of the seat |

Rules: Helium always over Hydrogen. Neon is the default heavy model. Carbon only as escalation when Neon on high gets stuck on long-horizon work.

---

## Audit and logging (all roles)

- Every board change, assignment, verdict, spawn, summon, merge request, and permission-relevant action is logged with: timestamp, actor (role + seat), ticket ID, action, and before/after state where applicable **[PROPOSED exact schema — CO-012 is the machine-enforced charter schema ticket]**.
- Logs are append-only (entries can be added, never edited or deleted) **[PROPOSED]**.
- Jeff can read all logs **[PROPOSED]**. No agent can alter its own log entries **[PROPOSED]**.
- Model and thinking level are recorded per work session so cost/quality can be reviewed per seat **[PROPOSED]**.

---

## Related tickets

- **CO-008** — Three-way file ownership rules (personal desks blocked for peers/QA, scoped ticket worktrees, locked Handoff Tray).
- **CO-009** — Git Handoff Tray (`handoff.yaml` + exact `head_sha`) and QA-gated merge service (including logged `CEO_OVERRIDE`).
- **CO-010** — Contractor ephemeral hot-desk; access revocation at ticket close.
- **CO-011** — Agent succession modes (`inherit`, `archive`, `selective`) recommended by audits and approved by Jeff.
- **CO-012** — Machine-enforced role charter schema (`charters/<role>/charter.yaml` → `.agents/agents/<role>/agent.md` + Go policy guards). This spec is the human-readable source those charters encode.
- **CO-013** — Boss orchestrator charter (`krew-lead`) + 6 `gemini-helium-low` JSON-schema decision helpers.
- **CO-014** — QA verifier charter (clean detached worktree, `ErrQAVetoImmutable`, logged `CEO_OVERRIDE`).
- **CO-015** — Architect spec charter (shared contracts + non-mergeable prototype sandbox). *(Repo sync note: update the `Architect` role entry at `kanban/project.json:105` from `prototype/` to `.office/prototypes/<ticket>/` to match `CO-015` and `CO-033`.)*
- **CO-016** — Working department leads + staff tiered delegation (`Boss → Lead → Staff/Helper` depth cap). *Repo sync note (pending Jeff ratification):* remove `gemini-4-hydrogen-medium` from `CO-016`'s up-tier escalation ladder (`Helium → Neon → Carbon`), and update the **9 other open tickets** in `kanban/project.json` that still list `gemini-4-hydrogen-medium` or `gemini-4-hydrogen-high` (`CO-010`, `CO-011`, `CO-018`, `CO-019`, `CO-020`, `CO-024`, `CO-028`, `CO-031`, `CO-034`) plus the `Staff (Down-Tier)` role default (note: `CO-001` and `CO-006` are already `Done`). If Jeff approves the Neon-default assignment rule, also update the **3 Carbon role defaults** (`Boss`, `Architect`, `Outside Audit Firm`) and the **5 open tickets** with `agy_model: gemini-4-carbon-high` (`CO-012`, `CO-013`, `CO-015`, `CO-022`, `CO-033`).
- **CO-017** — CEO Knock Gate, 2× false-emergency knock debt ledger, never-blocked `safety_ethics` bypass, and `'Boss has a word'` coaching trigger. *(Sync note when built: restrict `'Boss has a word'` coaching task visibility to Boss, Jeff, and the **Persistent** Auditor — excluding Fresh-Eyes' blind evidence view.)*
- **CO-018** — Three-board view engine (Roll-Up, Whole Company, and Department projections).
- **CO-021** — Shadow-replay finished tickets to evaluate new models (feeds HR and Audit model-swap evidence).
- **CO-022** — Two-person Outside Audit Firm (blind hash-locked Fresh-Eyes first, Returning reconciliation second with preserved `dissent[]`, direct CEO tripwires).
- **Net-new `M2` charter tickets needed on repo sync (no GitHub issue numbers assigned yet; tracked for creation once Jeff ratifies this draft):** **Planner charter** (`charters/planner/charter.yaml`, adapting existing `planner-automated`) and **HR charter** (`charters/hr/charter.yaml`, draft-only bot creator & model-lifecycle tracker) do not yet have standalone `M2` tickets in `kanban/project.json`. Also attach a guard-carveout follow-up to `CO-022` (not `CO-008`, which is already `Done`) so `internal/territory/guard.go` (lines 241–251) blocks both `RoleBoss` and **non-owner `RoleAuditor`** — using **seat identity** (since Fresh-Eyes and Persistent share `RoleAuditor`, `guard.go:28`) plus a way to distinguish unlocked drafts from locked reports or other desk files (path convention or lock metadata) — from reading unlocked auditor drafts, while preserving the draft owner's own desk access.

---

## Open questions for Jeff

1. **Dev granularity beyond frontend/backend:** Stay with two leads, or add specialists later (e.g., a React specialist, a full-stack seat)? Starter spec assumes exactly frontend + backend.
2. **December 21 charter drafts:** The lead/staff/contractor charter drafts from December 21 were never separately approved. Approve, revise, or replace with this spec as the source?
3. **Boss model tier:** Neon recommended. Carbon for the boss, or Neon with Carbon escalation like everyone else?
4. **Contractor access revocation mechanics:** Revocation at ticket close is decided (CO-010); the mechanics aren't — automatic on close vs. boss-confirmed, and what happens to contractor outputs/inputs retention?
5. **Model assignment ruling:** Neon for judgment seats / Helium for bounded work is Griffin's recommendation. Confirm as the rule?
6. **Carbon escalation approval:** Who approves a Carbon escalation — boss, Jeff, or automatic under a budget cap?
7. **Staff count per department** at start (0 = v1 runs purely on `Lead → Sub-agents`; ≥1 = permanent builders with persistent domain memory **[PROPOSED]**).
8. **Ticket closing:** Who closes a ticket after Jeff merges — boss automatically, or Jeff?
9. **Audit cadence/thresholds:** `CO-022` defines `scheduled`, `summoned`, and `threshold` tripwires (escaped bugs, rework loops, knock bounces, cost drift) that notify Jeff directly without Boss approval. What exact schedule and threshold numbers should v1 start with?
10. **Who reviews HR's charter drafts before Jeff approves:** Auditors cover Boss compliance (with `boss_is_problem` knocks in `CO-017` and direct-to-Jeff tripwires in `CO-022`), so Boss cannot suppress audits of itself. For HR's new/revised charter drafts, should **Architect** or **Fresh-Eyes Auditor** run a pre-check before the draft lands on Jeff's desk, or does Jeff review HR's drafts directly?
11. **Persistent auditor memory retention:** How long does the incident log keep entries — forever, or aged out after a set period? Who can read it (boss/Jeff/HR read-only assumed **[PROPOSED]**)?
