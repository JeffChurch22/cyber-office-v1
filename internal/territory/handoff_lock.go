package territory

import (
	"context"
	"fmt"

	"github.com/jbrinkman/kairon/internal/store"
)

// HandoffLockChecker reports whether a ticket's Handoff Tray is locked after
// submission.
type HandoffLockChecker interface {
	IsHandoffLocked(ctx context.Context, ticketID string) (bool, error)
}

// StoreHandoffLockChecker checks SQLite handoff records via *store.Store.
type StoreHandoffLockChecker struct {
	store *store.Store
}

// NewStoreHandoffLockChecker returns a HandoffLockChecker backed by s.
func NewStoreHandoffLockChecker(s *store.Store) *StoreHandoffLockChecker {
	return &StoreHandoffLockChecker{store: s}
}

// IsHandoffLocked returns true when any handoff row for ticketID is not
// "superseded". A nil store fails closed by returning (true, ErrInvalidPolicy).
func (c *StoreHandoffLockChecker) IsHandoffLocked(ctx context.Context, ticketID string) (bool, error) {
	if c == nil || c.store == nil {
		return true, fmt.Errorf("%w: handoff lock store is nil", ErrInvalidPolicy)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return true, err
		}
	}
	handoffs, err := c.store.ListHandoffsByTicket(ctx, ticketID)
	if err != nil {
		return true, err
	}
	for _, h := range handoffs {
		if h.Status != "superseded" {
			return true, nil
		}
	}
	return false, nil
}

// GrantChecker verifies an active contractor ticket grant (hook for CO-010).
type GrantChecker interface {
	CheckGrant(ctx context.Context, seatID, ticketID string) error
}

// ScopedGrantChecker optionally validates both the active contractor grant and
// that relPath inside the ticket worktree matches the grant's allowed globs.
type ScopedGrantChecker interface {
	GrantChecker
	CheckGrantPath(ctx context.Context, seatID, ticketID, relPath string) error
}
