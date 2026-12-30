// Package handoff implements the Cyber Office Git Handoff Tray and QA-gated
// merge service (CO-009).
//
// Builders work in isolated Git worktrees created via Kairon's
// worktree-create.sh script and submit clean branches with a locked
// handoff.yaml manifest under .office/handoff/<ticket>/. QA Verifiers check out
// the exact submitted head_sha in a fresh detached worktree, and merging into
// the base branch succeeds only when SQLite records either a QA PASS verdict or
// a CEO override (actor == "ceo" with a non-empty reason) for that exact
// head_sha.
package handoff
