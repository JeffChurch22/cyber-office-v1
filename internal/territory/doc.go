// Package territory enforces Cyber Office's three-way file ownership rules.
//
// Every file access goes through PathAuthorizer, which resolves symlinks and
// irregular path components before checking rules across three zones inside
// WorkspaceRoot:
//
//   - .office/desks/<seat>/: Personal desks. The owning permanent seat can read
//     and write; Boss, CEO, and Auditor can read only; peers and contractors
//     cannot enter.
//   - .worktrees/<worktree>/: Active project worktrees. Access is limited to
//     assigned worktrees and matching ReadGlobs/WriteGlobs, minus ForbiddenGlobs.
//     QA Verifier and Auditor can never write here.
//   - .office/handoff/<ticket>/: Locked Handoff Tray. Lead or Contractor can
//     create files before submission, QA Verifier is read-only, and nobody can
//     write once handoff.yaml exists on disk or the store marks a handoff locked.
//
// Everything outside those three zones (including production source files,
// .git/, and the SQLite state database) is denied by default.
//
// PathAuthorizer implements both acp.PathAuthorizer / acp.RootConfiningAuthorizer
// (for live ACP ReadTextFile and WriteTextFile calls) and AuthorizeToolCall
// (for pre-tool hooks).
//
// ContractorManager manages temporary contractor desks (.worktrees/contractor-<ticket>/),
// Boss budget caps with CEO knock escalation, scoped grant tokens for PathAuthorizer,
// and automatic close-time revocation and archival (.office/archives/tickets/<ticket>/).
package territory
