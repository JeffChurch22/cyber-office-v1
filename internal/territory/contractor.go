package territory

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jbrinkman/kairon/internal/store"
)

// DefaultContractorGrantTTL is used when ContractorConfig.GrantTTL is zero.
const DefaultContractorGrantTTL = 24 * time.Hour

// Sentinel errors returned by ContractorManager and contractor grant checkers.
var (
	ErrCEOApprovalRequired = errors.New("territory: contractor budget exceeds boss cap; ceo approval required")
	ErrGrantNotFound       = errors.New("territory: contractor grant not found")
	ErrInvalidGrant        = errors.New("territory: invalid contractor grant")
	ErrGrantRevoked        = errors.New("territory: contractor grant revoked")
	ErrGrantExpired        = errors.New("territory: contractor grant expired")
	ErrGrantMismatch       = errors.New("territory: contractor grant does not match seat or ticket")
	ErrGrantAlreadyActive  = errors.New("territory: ticket already has an active contractor grant")
	ErrGrantScopeDenied    = errors.New("territory: path outside contractor grant scope")
)

// ContractorConfig configures a ContractorManager.
type ContractorConfig struct {
	WorkspaceRoot    string
	Store            *store.Store
	BossBudgetCapUSD float64
	GrantTTL         time.Duration
	Now              func() time.Time
}

// EngagementResult is returned by Engage and ApprovePendingGrant.
type EngagementResult struct {
	Status       string
	Grant        store.ContractorGrant
	Token        string
	WorktreePath string
	KnockID      string
}

// RevocationResult is returned by RevokeOnClose.
type RevocationResult struct {
	TicketID        string
	RevokedGrantIDs []string
	ContractorIDs   []string
	ArchivePath     string
	ArchiveRelPath  string
	WorktreeRemoved bool
	Event           store.Event
}

// ContractorManager manages temporary contractor worktrees, scoped grant tokens,
// Boss budget cap checks, and close-time access revocation.
type ContractorManager struct {
	workspaceRoot    string
	store            *store.Store
	bossBudgetCapUSD float64
	grantTTL         time.Duration
	now              func() time.Time

	mu sync.Mutex
}

// NewContractorManager validates cfg and constructs a ContractorManager.
func NewContractorManager(cfg ContractorConfig) (*ContractorManager, error) {
	if strings.TrimSpace(cfg.WorkspaceRoot) == "" {
		return nil, fmt.Errorf("%w: workspace root is required", ErrInvalidPolicy)
	}
	wsRoot, err := ResolveRealPath(cfg.WorkspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid workspace root %q: %v", ErrInvalidPolicy, cfg.WorkspaceRoot, err)
	}
	info, err := os.Stat(wsRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: workspace root %q: %v", ErrInvalidPolicy, cfg.WorkspaceRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: workspace root %q is not a directory", ErrInvalidPolicy, cfg.WorkspaceRoot)
	}
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalidPolicy)
	}
	if math.IsNaN(cfg.BossBudgetCapUSD) || math.IsInf(cfg.BossBudgetCapUSD, 0) || cfg.BossBudgetCapUSD < 0 {
		return nil, fmt.Errorf("%w: boss budget cap must be finite and non-negative", ErrInvalidPolicy)
	}
	ttl := cfg.GrantTTL
	if ttl == 0 {
		ttl = DefaultContractorGrantTTL
	}
	if ttl < 0 {
		return nil, fmt.Errorf("%w: grant TTL must be positive", ErrInvalidPolicy)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	return &ContractorManager{
		workspaceRoot:    wsRoot,
		store:            cfg.Store,
		bossBudgetCapUSD: cfg.BossBudgetCapUSD,
		grantTTL:         ttl,
		now:              nowFn,
	}, nil
}

// Engage sets up a temporary contractor workspace (.worktrees/contractor-<ticket>/)
// and issues a scoped, time-bounded grant token for PathAuthorizer.
//
// When budgetCeilingUSD exceeds BossBudgetCapUSD and approvedBy is not "ceo",
// setup pauses without creating a worktree or token, records a pending_ceo grant,
// queues a blocked_on_ceo knock in SQLite, and returns ErrCEOApprovalRequired.
func (m *ContractorManager) Engage(
	ctx context.Context,
	contractorID, ticketID string,
	scopeGlobs []string,
	budgetCeilingUSD float64,
	approvedBy string,
) (EngagementResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return EngagementResult{}, err
		}
	}
	if m == nil {
		return EngagementResult{}, fmt.Errorf("%w: contractor manager is nil", ErrInvalidPolicy)
	}
	if err := validateSegment("contractor_id", contractorID); err != nil {
		return EngagementResult{}, err
	}
	if err := validateSegment("ticket_id", ticketID); err != nil {
		return EngagementResult{}, err
	}
	if len(scopeGlobs) == 0 {
		return EngagementResult{}, fmt.Errorf("%w: at least one scope glob is required", ErrInvalidPolicy)
	}
	validatedGlobs, err := copyValidatedGlobs(scopeGlobs)
	if err != nil {
		return EngagementResult{}, err
	}
	if math.IsNaN(budgetCeilingUSD) || math.IsInf(budgetCeilingUSD, 0) || budgetCeilingUSD < 0 {
		return EngagementResult{}, fmt.Errorf("%w: budget ceiling must be finite and non-negative", ErrInvalidGrant)
	}
	if approvedBy != "boss" && approvedBy != "ceo" {
		return EngagementResult{}, fmt.Errorf("%w: approver %q must be \"boss\" or \"ceo\"", ErrInvalidGrant, approvedBy)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	seat, err := m.store.GetSeat(ctx, contractorID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return EngagementResult{}, fmt.Errorf("%w: contractor seat %q not found", ErrInvalidGrant, contractorID)
		}
		return EngagementResult{}, err
	}
	if seat.Kind != "contractor" {
		return EngagementResult{}, fmt.Errorf("%w: seat %q has kind %q, want contractor", ErrInvalidGrant, contractorID, seat.Kind)
	}

	if _, err := m.store.GetTicket(ctx, ticketID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return EngagementResult{}, fmt.Errorf("%w: ticket %q not found", ErrInvalidGrant, ticketID)
		}
		return EngagementResult{}, err
	}

	if existing, err := m.store.GetActiveContractorGrantByTicket(ctx, ticketID); err == nil {
		return EngagementResult{}, fmt.Errorf("%w: ticket %q already has active grant %q", ErrGrantAlreadyActive, ticketID, existing.ID)
	} else if !errors.Is(err, store.ErrNotFound) {
		return EngagementResult{}, err
	}

	grantID, err := randomHexID("cg", 12)
	if err != nil {
		return EngagementResult{}, err
	}

	// Enforce Boss spending cap: amounts above cap pause setup and send a CEO knock.
	if approvedBy != "ceo" && budgetCeilingUSD > m.bossBudgetCapUSD {
		if _, err := m.store.GetSeat(ctx, approvedBy); err != nil {
			return EngagementResult{}, fmt.Errorf("%w: approver seat %q not found for ceo knock: %v", ErrInvalidGrant, approvedBy, err)
		}
		knockID, err := randomHexID("knock-cg", 12)
		if err != nil {
			return EngagementResult{}, err
		}
		pendingGrant := store.ContractorGrant{
			ID:               grantID,
			ContractorID:     contractorID,
			TicketID:         ticketID,
			ScopeGlobs:       validatedGlobs,
			BudgetCeilingUSD: budgetCeilingUSD,
			ApprovedBy:       approvedBy,
			Status:           store.ContractorGrantPendingCEO,
			KnockID:          knockID,
		}
		knock := store.Knock{
			ID:       knockID,
			SeatID:   approvedBy,
			Category: "blocked_on_ceo",
			Status:   "pending",
			TicketID: ticketID,
			Summary: fmt.Sprintf(
				"Contractor %s on ticket %s requests $%.2f budget ceiling (exceeds Boss cap of $%.2f)",
				contractorID, ticketID, budgetCeilingUSD, m.bossBudgetCapUSD,
			),
		}
		if _, err := m.store.CreatePendingContractorGrantWithKnock(ctx, pendingGrant, knock, approvedBy); err != nil {
			return EngagementResult{}, err
		}
		stored, err := m.store.GetContractorGrant(ctx, grantID)
		if err != nil {
			return EngagementResult{}, err
		}
		return EngagementResult{
			Status:  store.ContractorGrantPendingCEO,
			Grant:   stored,
			KnockID: knockID,
		}, ErrCEOApprovalRequired
	}

	token, tokenHash, err := generateGrantToken()
	if err != nil {
		return EngagementResult{}, err
	}
	expiresAt := m.now().UTC().Add(m.grantTTL)
	relWT := contractorWorktreeRelPath(ticketID)

	grant := store.ContractorGrant{
		ID:               grantID,
		ContractorID:     contractorID,
		TicketID:         ticketID,
		TokenHash:        tokenHash,
		ScopeGlobs:       validatedGlobs,
		BudgetCeilingUSD: budgetCeilingUSD,
		ApprovedBy:       approvedBy,
		Status:           store.ContractorGrantActive,
		WorktreePath:     relWT,
		ExpiresAt:        expiresAt,
	}
	// Acquire the unique active grant slot in SQLite BEFORE touching disk so a
	// losing concurrent manager/process never deletes the winning grant's worktree.
	if _, err := m.store.CreateContractorGrant(ctx, grant, approvedBy); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return EngagementResult{}, fmt.Errorf("%w: %v", ErrGrantAlreadyActive, err)
		}
		return EngagementResult{}, err
	}

	absWT, err := prepareCleanWorktree(m.workspaceRoot, ticketID)
	if err != nil {
		if rbErr := m.store.RevokeContractorGrantByID(ctx, grantID, approvedBy, "worktree_setup_failed"); rbErr != nil && !errors.Is(rbErr, store.ErrNotFound) {
			return EngagementResult{}, errors.Join(err, rbErr)
		}
		return EngagementResult{}, err
	}

	stored, err := m.store.GetContractorGrant(ctx, grantID)
	if err != nil {
		return EngagementResult{}, err
	}

	return EngagementResult{
		Status:       store.ContractorGrantActive,
		Grant:        stored,
		Token:        token,
		WorktreePath: absWT,
	}, nil
}

// ApprovePendingGrant lets the CEO approve a paused pending_ceo contractor
// grant, creating its clean worktree and issuing a fresh active grant token.
func (m *ContractorManager) ApprovePendingGrant(ctx context.Context, grantID, approvedBy string) (EngagementResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return EngagementResult{}, err
		}
	}
	if m == nil {
		return EngagementResult{}, fmt.Errorf("%w: contractor manager is nil", ErrInvalidPolicy)
	}
	if approvedBy != "ceo" {
		return EngagementResult{}, store.ErrCEOOnly
	}
	if strings.TrimSpace(grantID) == "" {
		return EngagementResult{}, fmt.Errorf("%w: grant_id is required", ErrInvalidGrant)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	pending, err := m.store.GetContractorGrant(ctx, grantID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return EngagementResult{}, fmt.Errorf("%w: %s", ErrGrantNotFound, grantID)
		}
		return EngagementResult{}, err
	}
	if pending.Status == store.ContractorGrantActive {
		return EngagementResult{}, fmt.Errorf("%w: grant %q is already active for ticket %q", ErrGrantAlreadyActive, grantID, pending.TicketID)
	}
	if pending.Status != store.ContractorGrantPendingCEO {
		return EngagementResult{}, fmt.Errorf("%w: grant %q is in status %q, want %q", ErrInvalidGrant, grantID, pending.Status, store.ContractorGrantPendingCEO)
	}
	if err := validateSegment("ticket_id", pending.TicketID); err != nil {
		return EngagementResult{}, err
	}
	if existing, err := m.store.GetActiveContractorGrantByTicket(ctx, pending.TicketID); err == nil {
		return EngagementResult{}, fmt.Errorf("%w: ticket %q already has active grant %q", ErrGrantAlreadyActive, pending.TicketID, existing.ID)
	} else if !errors.Is(err, store.ErrNotFound) {
		return EngagementResult{}, err
	}

	token, tokenHash, err := generateGrantToken()
	if err != nil {
		return EngagementResult{}, err
	}
	expiresAt := m.now().UTC().Add(m.grantTTL)
	relWT := contractorWorktreeRelPath(pending.TicketID)

	// Acquire the unique active grant slot in SQLite BEFORE touching disk so a
	// losing concurrent approval never deletes the winning grant's worktree.
	activated, _, err := m.store.ActivatePendingContractorGrant(ctx, grantID, tokenHash, relWT, expiresAt, approvedBy)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return EngagementResult{}, fmt.Errorf("%w: %v", ErrGrantAlreadyActive, err)
		}
		return EngagementResult{}, err
	}

	absWT, err := prepareCleanWorktree(m.workspaceRoot, pending.TicketID)
	if err != nil {
		if rbErr := m.store.RevokeContractorGrantByID(ctx, grantID, approvedBy, "worktree_setup_failed"); rbErr != nil && !errors.Is(rbErr, store.ErrNotFound) {
			return EngagementResult{}, errors.Join(err, rbErr)
		}
		return EngagementResult{}, err
	}

	return EngagementResult{
		Status:       store.ContractorGrantActive,
		Grant:        activated,
		Token:        token,
		WorktreePath: absWT,
	}, nil
}

// RevokeOnClose immediately expires all contractor grants for ticketID,
// reconciles affected contractor seats (keeping them working if another active
// grant remains, or resetting to idle while preserving profile info), zips the
// temporary worktree into .office/archives/tickets/<ticket>/, deletes the active
// worktree, leaves Handoff Tray deliverables untouched, and logs
// contractor.access_revoked.
func (m *ContractorManager) RevokeOnClose(ctx context.Context, ticketID string) (RevocationResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return RevocationResult{}, err
		}
	}
	if m == nil {
		return RevocationResult{}, fmt.Errorf("%w: contractor manager is nil", ErrInvalidPolicy)
	}
	if err := validateSegment("ticket_id", ticketID); err != nil {
		return RevocationResult{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Step 1: Immediately revoke grants in SQLite so concurrent PathAuthorizer
	// calls fail closed before archiving and worktree removal begin.
	revoked, err := m.store.RevokeContractorGrantsForTicket(ctx, ticketID, "system")
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return RevocationResult{}, fmt.Errorf("%w: no active or pending contractor grants for ticket %q", ErrGrantNotFound, ticketID)
		}
		return RevocationResult{}, err
	}

	grantIDs := make([]string, 0, len(revoked))
	worktreeGrantIDs := make([]string, 0, len(revoked))
	contractorIDs := make([]string, 0, len(revoked))
	seenContractors := make(map[string]bool, len(revoked))
	for _, g := range revoked {
		grantIDs = append(grantIDs, g.ID)
		if g.WorktreePath != "" {
			worktreeGrantIDs = append(worktreeGrantIDs, g.ID)
		}
		if !seenContractors[g.ContractorID] {
			seenContractors[g.ContractorID] = true
			contractorIDs = append(contractorIDs, g.ContractorID)
		}
	}

	result := RevocationResult{
		TicketID:        ticketID,
		RevokedGrantIDs: grantIDs,
		ContractorIDs:   contractorIDs,
	}

	// Step 2: Archive and delete .worktrees/contractor-<ticket>/ if it exists.
	var cleanupErr error
	absWT, exists, inspectErr := inspectContractorWorktree(m.workspaceRoot, ticketID)
	if inspectErr != nil {
		cleanupErr = inspectErr
	} else if exists {
		archiveTag := grantIDs[0]
		if len(worktreeGrantIDs) > 0 {
			archiveTag = worktreeGrantIDs[0]
		}
		archiveName := fmt.Sprintf(
			"contractor-%s-%s-%s.zip",
			ticketID,
			m.now().UTC().Format("20060102T150405Z"),
			archiveTag,
		)
		archiveAbs, archiveRel, zipErr := archiveWorktreeToZip(m.workspaceRoot, ticketID, archiveName)
		if zipErr != nil {
			cleanupErr = zipErr
		} else {
			result.ArchivePath = archiveAbs
			result.ArchiveRelPath = archiveRel
			if rmErr := removeContractorWorktree(m.workspaceRoot, ticketID, absWT); rmErr != nil {
				cleanupErr = rmErr
			} else {
				result.WorktreeRemoved = true
			}
		}
	}

	// Step 3: Record archive path and append contractor.access_revoked event.
	cleanupErrMsg := ""
	if cleanupErr != nil {
		cleanupErrMsg = cleanupErr.Error()
	}
	ev, finErr := m.store.FinalizeContractorRevocation(
		ctx,
		ticketID,
		grantIDs,
		contractorIDs,
		result.ArchiveRelPath,
		result.WorktreeRemoved,
		cleanupErrMsg,
		"system",
	)
	if finErr != nil {
		if cleanupErr != nil {
			return result, errors.Join(cleanupErr, finErr)
		}
		return result, finErr
	}
	result.Event = ev
	if cleanupErr != nil {
		return result, cleanupErr
	}
	return result, nil
}

// TokenGrantChecker returns an immutable ScopedGrantChecker bound to one exact
// contractor grant token. Every authorization call re-checks SQLite so
// revocation and expiration take effect immediately even if the contractor is
// later re-hired on the same ticket with a new token.
func (m *ContractorManager) TokenGrantChecker(token string) ScopedGrantChecker {
	tokenHash := ""
	if strings.TrimSpace(token) != "" {
		tokenHash = hashGrantToken(token)
	}
	return &tokenGrantChecker{
		mgr:       m,
		tokenHash: tokenHash,
	}
}

// AuthorizerForToken validates token and constructs a PathAuthorizer confined
// to the grant's contractor seat, ticket worktree, scope globs, and handoff tray.
func (m *ContractorManager) AuthorizerForToken(ctx context.Context, token string, forbiddenGlobs ...string) (*PathAuthorizer, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if m == nil {
		return nil, fmt.Errorf("%w: contractor manager is nil", ErrInvalidPolicy)
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("%w: empty grant token", ErrInvalidGrant)
	}

	grant, err := m.lookupAndValidateToken(ctx, hashGrantToken(token), "", "")
	if err != nil {
		return nil, err
	}

	return NewPathAuthorizer(Policy{
		WorkspaceRoot:  m.workspaceRoot,
		SeatID:         grant.ContractorID,
		Role:           RoleContractor,
		ActiveTickets:  []string{grant.TicketID},
		ReadGlobs:      grant.ScopeGlobs,
		WriteGlobs:     grant.ScopeGlobs,
		ForbiddenGlobs: forbiddenGlobs,
		HandoffLock:    NewStoreHandoffLockChecker(m.store),
		GrantChecker:   m.TokenGrantChecker(token),
	})
}

// IdleAuthorizer constructs a PathAuthorizer for a contractor with no active
// ticket. All reads and writes across every workspace zone are denied.
func (m *ContractorManager) IdleAuthorizer(contractorID string) (*PathAuthorizer, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: contractor manager is nil", ErrInvalidPolicy)
	}
	return NewPathAuthorizer(Policy{
		WorkspaceRoot: m.workspaceRoot,
		SeatID:        contractorID,
		Role:          RoleContractor,
		GrantChecker:  m.TokenGrantChecker(""),
	})
}

// CheckGrant implements GrantChecker by verifying that seatID currently holds
// an active, unexpired grant for ticketID.
func (m *ContractorManager) CheckGrant(ctx context.Context, seatID, ticketID string) error {
	_, err := m.lookupActiveGrantForTicket(ctx, seatID, ticketID)
	return err
}

// CheckGrantPath implements ScopedGrantChecker by verifying both an active,
// unexpired grant for (seatID, ticketID) and that relPath matches ScopeGlobs.
func (m *ContractorManager) CheckGrantPath(ctx context.Context, seatID, ticketID, relPath string) error {
	grant, err := m.lookupActiveGrantForTicket(ctx, seatID, ticketID)
	if err != nil {
		return err
	}
	if !matchAnyGlob(grant.ScopeGlobs, relPath) {
		return fmt.Errorf("%w: %q not allowed by grant %q", ErrGrantScopeDenied, relPath, grant.ID)
	}
	return nil
}

type tokenGrantChecker struct {
	mgr       *ContractorManager
	tokenHash string
}

func (c *tokenGrantChecker) CheckGrant(ctx context.Context, seatID, ticketID string) error {
	if c == nil || c.mgr == nil || c.tokenHash == "" {
		return fmt.Errorf("%w: missing contractor grant token", ErrInvalidGrant)
	}
	_, err := c.mgr.lookupAndValidateToken(ctx, c.tokenHash, seatID, ticketID)
	return err
}

func (c *tokenGrantChecker) CheckGrantPath(ctx context.Context, seatID, ticketID, relPath string) error {
	if c == nil || c.mgr == nil || c.tokenHash == "" {
		return fmt.Errorf("%w: missing contractor grant token", ErrInvalidGrant)
	}
	grant, err := c.mgr.lookupAndValidateToken(ctx, c.tokenHash, seatID, ticketID)
	if err != nil {
		return err
	}
	if !matchAnyGlob(grant.ScopeGlobs, relPath) {
		return fmt.Errorf("%w: %q not allowed by grant %q", ErrGrantScopeDenied, relPath, grant.ID)
	}
	return nil
}

func (m *ContractorManager) lookupAndValidateToken(ctx context.Context, tokenHash, seatID, ticketID string) (store.ContractorGrant, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return store.ContractorGrant{}, err
		}
	}
	grant, err := m.store.GetContractorGrantByTokenHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.ContractorGrant{}, ErrGrantNotFound
		}
		return store.ContractorGrant{}, err
	}
	if seatID != "" && grant.ContractorID != seatID {
		return store.ContractorGrant{}, fmt.Errorf("%w: grant belongs to %q, not %q", ErrGrantMismatch, grant.ContractorID, seatID)
	}
	if ticketID != "" && grant.TicketID != ticketID {
		return store.ContractorGrant{}, fmt.Errorf("%w: grant is for ticket %q, not %q", ErrGrantMismatch, grant.TicketID, ticketID)
	}
	if err := m.validateGrantState(grant); err != nil {
		return store.ContractorGrant{}, err
	}
	return grant, nil
}

func (m *ContractorManager) lookupActiveGrantForTicket(ctx context.Context, seatID, ticketID string) (store.ContractorGrant, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return store.ContractorGrant{}, err
		}
	}
	if m == nil || m.store == nil {
		return store.ContractorGrant{}, fmt.Errorf("%w: contractor manager is nil", ErrInvalidPolicy)
	}
	grant, err := m.store.GetActiveContractorGrantByTicket(ctx, ticketID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.ContractorGrant{}, ErrGrantNotFound
		}
		return store.ContractorGrant{}, err
	}
	if grant.ContractorID != seatID {
		return store.ContractorGrant{}, fmt.Errorf("%w: active grant belongs to %q, not %q", ErrGrantMismatch, grant.ContractorID, seatID)
	}
	if err := m.validateGrantState(grant); err != nil {
		return store.ContractorGrant{}, err
	}
	return grant, nil
}

func (m *ContractorManager) validateGrantState(grant store.ContractorGrant) error {
	switch grant.Status {
	case store.ContractorGrantActive:
		if !m.now().UTC().Before(grant.ExpiresAt) {
			return fmt.Errorf("%w: grant %q expired at %s", ErrGrantExpired, grant.ID, grant.ExpiresAt.UTC().Format(time.RFC3339))
		}
		return nil
	case store.ContractorGrantRevoked:
		return fmt.Errorf("%w: grant %q was revoked", ErrGrantRevoked, grant.ID)
	case store.ContractorGrantPendingCEO:
		return fmt.Errorf("%w: grant %q is awaiting ceo approval", ErrCEOApprovalRequired, grant.ID)
	case store.ContractorGrantExpired:
		return fmt.Errorf("%w: grant %q expired", ErrGrantExpired, grant.ID)
	default:
		return fmt.Errorf("%w: grant %q has status %q", ErrInvalidGrant, grant.ID, grant.Status)
	}
}

func contractorWorktreeRelPath(ticketID string) string {
	return ".worktrees/contractor-" + ticketID
}

func contractorWorktreeAbsPath(wsRoot, ticketID string) string {
	return filepath.Join(wsRoot, ".worktrees", "contractor-"+ticketID)
}

func inspectContractorWorktree(wsRoot, ticketID string) (absWT string, exists bool, err error) {
	wtRoot := filepath.Join(wsRoot, ".worktrees")
	rootInfo, err := os.Lstat(wtRoot)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("territory: inspect .worktrees: %w", err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || rootInfo.Mode()&os.ModeIrregular != 0 || !rootInfo.IsDir() {
		return "", false, deny("refusing symlink or non-directory %q", wtRoot)
	}

	absWT = contractorWorktreeAbsPath(wsRoot, ticketID)
	info, err := os.Lstat(absWT)
	if errors.Is(err, os.ErrNotExist) {
		return absWT, false, nil
	}
	if err != nil {
		return absWT, false, fmt.Errorf("territory: inspect contractor worktree %q: %w", absWT, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
		return absWT, false, deny("refusing symlink or non-directory contractor worktree %q", absWT)
	}
	return absWT, true, nil
}

func removeContractorWorktree(wsRoot, ticketID, absWT string) error {
	checkedPath, exists, err := inspectContractorWorktree(wsRoot, ticketID)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if checkedPath != absWT {
		return deny("contractor worktree path mismatch for ticket %q", ticketID)
	}
	if err := os.RemoveAll(absWT); err != nil {
		return fmt.Errorf("territory: remove contractor worktree %q: %w", absWT, err)
	}
	return nil
}

// archiveWorktreeToZip archives all regular files inside
// .worktrees/contractor-<ticket>/ into .office/archives/tickets/<ticket>/<archiveName>.
// It descends through os.OpenRoot, skips symlinks and irregular entries so
// out-of-tree targets can never be exfiltrated, and atomically renames the zip.
func archiveWorktreeToZip(wsRoot, ticketID, archiveName string) (archiveAbs, archiveRel string, err error) {
	archiveDir, err := ensureRealDir(wsRoot, ".office", "archives", "tickets", ticketID)
	if err != nil {
		return "", "", err
	}

	wsOpenRoot, err := os.OpenRoot(wsRoot)
	if err != nil {
		return "", "", fmt.Errorf("territory: open workspace root for archive: %w", err)
	}
	wtParentRoot, err := openChildRealDir(wsOpenRoot, ".worktrees")
	_ = wsOpenRoot.Close()
	if err != nil {
		return "", "", err
	}
	wtRoot, err := openChildRealDir(wtParentRoot, "contractor-"+ticketID)
	_ = wtParentRoot.Close()
	if err != nil {
		return "", "", err
	}
	defer func() { _ = wtRoot.Close() }()

	tmpFile, err := os.CreateTemp(archiveDir, ".contractor-archive-*.zip.tmp")
	if err != nil {
		return "", "", fmt.Errorf("territory: create temp archive file: %w", err)
	}
	tmpPath := tmpFile.Name()
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(tmpFile)
	if err := zipDirWithinRoot(wtRoot, "", zw); err != nil {
		_ = zw.Close()
		_ = tmpFile.Close()
		return "", "", err
	}
	if err := zw.Close(); err != nil {
		_ = tmpFile.Close()
		return "", "", fmt.Errorf("territory: finalize zip archive: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", "", fmt.Errorf("territory: close temp archive: %w", err)
	}

	archiveAbs = filepath.Join(archiveDir, archiveName)
	if err := os.Rename(tmpPath, archiveAbs); err != nil {
		return "", "", fmt.Errorf("territory: rename archive to %q: %w", archiveAbs, err)
	}
	keepTmp = true
	archiveRel = path.Join(".office", "archives", "tickets", ticketID, archiveName)
	return archiveAbs, archiveRel, nil
}

func openChildRealDir(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("territory: inspect %q: %w", name, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
		return nil, deny("refusing symlink or non-directory %q", name)
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, fmt.Errorf("territory: open %q: %w", name, err)
	}
	return child, nil
}

func zipDirWithinRoot(root *os.Root, relDir string, zw *zip.Writer) error {
	openPath := "."
	if relDir != "" {
		openPath = filepath.FromSlash(relDir)
	}
	dirFile, err := root.Open(openPath)
	if err != nil {
		return fmt.Errorf("territory: open worktree dir %q: %w", relDir, err)
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return fmt.Errorf("territory: read worktree dir %q: %w", relDir, readErr)
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
			continue
		}
		childRel := name
		if relDir != "" {
			childRel = relDir + "/" + name
		}
		childOSRel := filepath.FromSlash(childRel)
		info, err := root.Lstat(childOSRel)
		if err != nil {
			return fmt.Errorf("territory: lstat %q: %w", childRel, err)
		}
		// Never follow symlinks or irregular entries into the archive.
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			continue
		}
		if info.IsDir() {
			if err := zipDirWithinRoot(root, childRel, zw); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}

		if err := writeZipFileEntry(root, childOSRel, childRel, info, zw); err != nil {
			return err
		}
	}
	return nil
}

func writeZipFileEntry(root *os.Root, osRel, slashRel string, _ os.FileInfo, zw *zip.Writer) error {
	f, err := root.Open(osRel)
	if err != nil {
		return fmt.Errorf("territory: open %q for archive: %w", slashRel, err)
	}
	defer func() { _ = f.Close() }()

	openInfo, err := f.Stat()
	if err != nil {
		return fmt.Errorf("territory: stat %q for archive: %w", slashRel, err)
	}
	if !openInfo.Mode().IsRegular() {
		return nil
	}

	hdr, err := zip.FileInfoHeader(openInfo)
	if err != nil {
		return fmt.Errorf("territory: zip header for %q: %w", slashRel, err)
	}
	hdr.Name = slashRel
	hdr.Method = zip.Deflate

	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return fmt.Errorf("territory: create zip entry %q: %w", slashRel, err)
	}
	if _, err := io.Copy(w, f); err != nil {
		return fmt.Errorf("territory: write zip entry %q: %w", slashRel, err)
	}
	return nil
}

func prepareCleanWorktree(wsRoot, ticketID string) (string, error) {
	wtRoot, err := ensureRealDir(wsRoot, ".worktrees")
	if err != nil {
		return "", err
	}
	wtName := "contractor-" + ticketID
	wtPath := filepath.Join(wtRoot, wtName)

	info, err := os.Lstat(wtPath)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
			return "", deny("refusing non-directory or symlink contractor worktree %q", wtPath)
		}
		if err := os.RemoveAll(wtPath); err != nil {
			return "", fmt.Errorf("territory: clean stale contractor worktree %q: %w", wtPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("territory: inspect contractor worktree %q: %w", wtPath, err)
	}

	if err := os.Mkdir(wtPath, 0o755); err != nil {
		return "", fmt.Errorf("territory: create contractor worktree %q: %w", wtPath, err)
	}
	return wtPath, nil
}

// ensureRealDir walks segments under base, creating missing directories and
// rejecting any symlink or irregular path component along the way.
func ensureRealDir(base string, segments ...string) (string, error) {
	cur := base
	for _, seg := range segments {
		next := filepath.Join(cur, seg)
		info, err := os.Lstat(next)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := os.Mkdir(next, 0o755); mkErr != nil {
				return "", fmt.Errorf("territory: create directory %q: %w", next, mkErr)
			}
			cur = next
			continue
		}
		if err != nil {
			return "", fmt.Errorf("territory: inspect directory %q: %w", next, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
			return "", deny("refusing symlink or non-directory %q", next)
		}
		cur = next
	}
	return cur, nil
}

func generateGrantToken() (token, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("territory: generate contractor grant token: %w", err)
	}
	token = "cg_" + hex.EncodeToString(buf)
	return token, hashGrantToken(token), nil
}

func hashGrantToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomHexID(prefix string, numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("territory: generate %s id: %w", prefix, err)
	}
	return prefix + "-" + hex.EncodeToString(buf), nil
}
