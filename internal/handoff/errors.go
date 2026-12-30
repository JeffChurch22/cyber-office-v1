package handoff

import (
	"errors"

	"github.com/jbrinkman/kairon/internal/store"
)

// Sentinel errors returned by the handoff service.
var (
	ErrInvalidConfig    = errors.New("handoff: invalid service configuration")
	ErrInvalidInput     = errors.New("handoff: invalid input")
	ErrMissingField     = errors.New("handoff: missing required manifest field")
	ErrDirtyWorktree    = errors.New("handoff: worktree has uncommitted or untracked changes")
	ErrNotBasedOnBase   = errors.New("handoff: branch head does not build on base_git_sha")
	ErrHeadMismatch     = errors.New("handoff: head_sha does not match branch tip")
	ErrHandoffLocked    = errors.New("handoff: handoff tray is locked")
	ErrNoActiveHandoff  = errors.New("handoff: no active handoff found for ticket")
	ErrMergeNotApproved = errors.New("handoff: merge not approved")
	ErrQAVetoed         = errors.New("handoff: qa verdict is FAIL")
	ErrStaleApproval    = errors.New("handoff: approval is for an older head_sha")
	ErrCEOOnly          = store.ErrCEOOnly
	ErrMergeConflict    = errors.New("handoff: merge failed")
	ErrWorktreeNotFound = errors.New("handoff: worktree not found")
	ErrWorktreeExists   = errors.New("handoff: worktree or branch already exists")
)
