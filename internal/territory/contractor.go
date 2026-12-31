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

	unlockTicket, err := lockTicketOperation(ctx, m.workspaceRoot, ticketID)
	if err != nil {
		return EngagementResult{}, err
	}
	defer unlockTicket()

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

	now := m.now().UTC()
	if _, err := m.store.ExpireDueContractorGrantsForTicket(ctx, ticketID, now, "system"); err != nil {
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
	expiresAt := now.Add(m.grantTTL)
	relWT := contractorWorktreeRelPath(ticketID)

	preserveExisting, err := m.shouldPreserveOpenWorktree(ctx, ticketID, contractorID)
	if err != nil {
		return EngagementResult{}, err
	}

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

	absWT, stored, err := m.prepareAndVerifyWorktree(ctx, grantID, ticketID, approvedBy, preserveExisting)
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

	initialPending, err := m.store.GetContractorGrant(ctx, grantID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return EngagementResult{}, fmt.Errorf("%w: %s", ErrGrantNotFound, grantID)
		}
		return EngagementResult{}, err
	}
	if err := validateSegment("ticket_id", initialPending.TicketID); err != nil {
		return EngagementResult{}, err
	}

	unlockTicket, err := lockTicketOperation(ctx, m.workspaceRoot, initialPending.TicketID)
	if err != nil {
		return EngagementResult{}, err
	}
	defer unlockTicket()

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

	now := m.now().UTC()
	if _, err := m.store.ExpireDueContractorGrantsForTicket(ctx, pending.TicketID, now, "system"); err != nil {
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
	expiresAt := now.Add(m.grantTTL)
	relWT := contractorWorktreeRelPath(pending.TicketID)

	preserveExisting, err := m.shouldPreserveOpenWorktree(ctx, pending.TicketID, pending.ContractorID)
	if err != nil {
		return EngagementResult{}, err
	}

	// Acquire the unique active grant slot in SQLite BEFORE touching disk so a
	// losing concurrent approval never deletes the winning grant's worktree.
	_, _, err = m.store.ActivatePendingContractorGrant(ctx, grantID, tokenHash, relWT, expiresAt, approvedBy)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return EngagementResult{}, fmt.Errorf("%w: %v", ErrGrantAlreadyActive, err)
		}
		if errors.Is(err, store.ErrInvalidInput) {
			return EngagementResult{}, fmt.Errorf("%w: %v", ErrInvalidGrant, err)
		}
		return EngagementResult{}, err
	}

	absWT, activated, err := m.prepareAndVerifyWorktree(ctx, grantID, pending.TicketID, approvedBy, preserveExisting)
	if err != nil {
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

	unlockTicket, err := lockTicketOperation(ctx, m.workspaceRoot, ticketID)
	if err != nil {
		return RevocationResult{}, err
	}
	defer unlockTicket()

	// Step 1: Immediately revoke grants in SQLite so concurrent PathAuthorizer
	// calls fail closed before archiving and worktree removal begin.
	revoked, revokeErr := m.store.RevokeContractorGrantsForTicket(ctx, ticketID, "system")
	if revokeErr != nil && !errors.Is(revokeErr, store.ErrNotFound) {
		return RevocationResult{}, revokeErr
	}

	// Identify the current worktree owner(s) and check for any unrecorded
	// grant-tagged archive already on disk from a prior interrupted close.
	// Never stamp a newly created archive onto older unrelated grants whose
	// worktree was already deleted in a previous close cycle.
	allGrants, listErr := m.store.ListContractorGrantsByTicketByActivation(ctx, ticketID)
	if listErr != nil {
		return RevocationResult{}, listErr
	}
	closeState, stateErr := m.store.ContractorCloseStateForTicket(ctx, ticketID)
	if stateErr != nil {
		return RevocationResult{}, stateErr
	}

	absWT, exists, inspectErr := inspectContractorWorktree(m.workspaceRoot, ticketID)

	// Mark grants whose worktree was superseded by a later grant on the same
	// ticket and worktree path (e.g., expired grant renewed in place).
	superseded := make([]bool, len(allGrants))
	for i := range allGrants {
		if allGrants[i].WorktreePath == "" {
			continue
		}
		for j := i + 1; j < len(allGrants); j++ {
			if allGrants[j].WorktreePath == allGrants[i].WorktreePath {
				superseded[i] = true
				break
			}
		}
	}

	var (
		latestUnarchivedGrant       *store.ContractorGrant
		latestArchivedNonSuperseded *store.ContractorGrant
		recoveredArchiveAbs         string
		recoveredArchiveRel         string
		recoveredGrantIDs           []string
		unarchivedWithWT            []store.ContractorGrant
		unfinalizedGrants           []store.ContractorGrant
	)
	for i := range allGrants {
		g := allGrants[i]
		if g.Status != store.ContractorGrantRevoked && g.Status != store.ContractorGrantExpired {
			continue
		}
		if g.WorktreePath == "" {
			// Recover revoked pending-only grants whose close crashed before
			// contractor.access_revoked, but exclude setup-rollback grants that
			// never belonged to a ticket close.
			if g.Status == store.ContractorGrantRevoked && !closeState.SetupFailed[g.ID] && !closeState.Finalized[g.ID] {
				unfinalizedGrants = append(unfinalizedGrants, allGrants[i])
			}
			continue
		}
		if g.ArchivePath == "" {
			archAbs, archRel, found, findErr := findGrantArchive(m.workspaceRoot, ticketID, g.ID)
			if findErr != nil && inspectErr == nil {
				inspectErr = findErr
			}
			if found {
				if recErr := m.store.RecordContractorArchivePath(ctx, ticketID, []string{g.ID}, archRel); recErr != nil {
					return RevocationResult{}, recErr
				}
				allGrants[i].ArchivePath = archRel
				recoveredArchiveAbs = archAbs
				recoveredArchiveRel = archRel
				recoveredGrantIDs = append(recoveredGrantIDs, g.ID)
				if !closeState.Finalized[g.ID] {
					unfinalizedGrants = append(unfinalizedGrants, allGrants[i])
				}
				if !superseded[i] {
					latestArchivedNonSuperseded = &allGrants[i]
				}
				continue
			}
			if !superseded[i] {
				unarchivedWithWT = append(unarchivedWithWT, g)
				latestUnarchivedGrant = &allGrants[i]
				// Recover unfinalized owners into eventGrantIDs even if the worktree
				// is already missing on disk; addArchiveGrant remains gated on exists.
				if !closeState.Finalized[g.ID] {
					unfinalizedGrants = append(unfinalizedGrants, allGrants[i])
				}
			}
			continue
		}
		if !closeState.Finalized[g.ID] {
			unfinalizedGrants = append(unfinalizedGrants, allGrants[i])
		}
		if !superseded[i] {
			latestArchivedNonSuperseded = &allGrants[i]
		}
	}

	if errors.Is(revokeErr, store.ErrNotFound) {
		if len(recoveredGrantIDs) == 0 && len(unarchivedWithWT) == 0 && len(unfinalizedGrants) == 0 && (!exists || len(allGrants) == 0) {
			if inspectErr != nil {
				return RevocationResult{}, inspectErr
			}
			return RevocationResult{}, fmt.Errorf("%w: no active or pending contractor grants for ticket %q", ErrGrantNotFound, ticketID)
		}
	}

	eventGrantIDs := make([]string, 0, len(revoked)+len(unarchivedWithWT)+len(recoveredGrantIDs)+len(unfinalizedGrants))
	seenEventGrantID := make(map[string]bool, len(revoked)+len(unarchivedWithWT)+len(recoveredGrantIDs)+len(unfinalizedGrants))
	archiveGrantIDs := make([]string, 0, len(revoked)+1)
	seenArchiveGrantID := make(map[string]bool, len(revoked)+1)
	worktreeGrantIDs := make([]string, 0, len(revoked)+1)
	contractorIDs := make([]string, 0, len(revoked)+len(unarchivedWithWT)+len(recoveredGrantIDs)+len(unfinalizedGrants))
	seenContractors := make(map[string]bool, len(revoked)+len(unarchivedWithWT)+len(recoveredGrantIDs)+len(unfinalizedGrants))

	addEventGrant := func(id, contractorID string) {
		if id != "" && !seenEventGrantID[id] {
			seenEventGrantID[id] = true
			eventGrantIDs = append(eventGrantIDs, id)
		}
		if contractorID != "" && !seenContractors[contractorID] {
			seenContractors[contractorID] = true
			contractorIDs = append(contractorIDs, contractorID)
		}
	}
	addArchiveGrant := func(id string) {
		if id != "" && !seenArchiveGrantID[id] {
			seenArchiveGrantID[id] = true
			archiveGrantIDs = append(archiveGrantIDs, id)
			worktreeGrantIDs = append(worktreeGrantIDs, id)
		}
	}

	for _, g := range revoked {
		addEventGrant(g.ID, g.ContractorID)
		if g.WorktreePath != "" {
			addArchiveGrant(g.ID)
		}
	}
	for _, gid := range recoveredGrantIDs {
		for _, g := range allGrants {
			if g.ID == gid {
				addEventGrant(g.ID, g.ContractorID)
				break
			}
		}
	}
	for _, g := range unfinalizedGrants {
		addEventGrant(g.ID, g.ContractorID)
	}
	if len(worktreeGrantIDs) == 0 && exists {
		if latestUnarchivedGrant != nil {
			addEventGrant(latestUnarchivedGrant.ID, latestUnarchivedGrant.ContractorID)
			addArchiveGrant(latestUnarchivedGrant.ID)
		} else if latestArchivedNonSuperseded != nil && !closeState.WorktreeRemoved[latestArchivedNonSuperseded.ID] && !closeState.Finalized[latestArchivedNonSuperseded.ID] {
			addEventGrant(latestArchivedNonSuperseded.ID, latestArchivedNonSuperseded.ContractorID)
			addArchiveGrant(latestArchivedNonSuperseded.ID)
		}
	}

	result := RevocationResult{
		TicketID:        ticketID,
		RevokedGrantIDs: eventGrantIDs,
		ContractorIDs:   contractorIDs,
	}

	// Step 2: Two-phase archive and delete of .worktrees/contractor-<ticket>/.
	// Persist archive_path in SQLite BEFORE removing the worktree so a crash or
	// DB error never orphans a zip without a DB pointer.
	var (
		cleanupErr         error
		currentArchiveAbs  string
		currentArchiveRel  string
		replaceArchivePath bool
	)
	if inspectErr != nil {
		cleanupErr = inspectErr
	} else if exists {
		var archiveTag string
		if len(worktreeGrantIDs) > 0 {
			archiveTag = worktreeGrantIDs[0]
		} else if len(archiveGrantIDs) > 0 {
			archiveTag = archiveGrantIDs[0]
		} else {
			tag, tagErr := randomHexID("leftover", 8)
			if tagErr != nil {
				cleanupErr = tagErr
			} else {
				archiveTag = tag
			}
		}

		// Only reuse a recorded archive when it belongs to the grant that owns
		// the current unremoved, unfinalized worktree AND the zip file actually exists on disk.
		var alreadyArchivedRel string
		var hadRecordedArchive bool
		for _, gid := range archiveGrantIDs {
			if closeState.WorktreeRemoved[gid] || closeState.Finalized[gid] {
				continue
			}
			for _, g := range allGrants {
				if g.ID == gid && g.ArchivePath != "" {
					hadRecordedArchive = true
					if archiveFileExists(m.workspaceRoot, g.ArchivePath, ticketID) {
						alreadyArchivedRel = g.ArchivePath
					}
					break
				}
			}
			if alreadyArchivedRel != "" {
				break
			}
		}

		if cleanupErr == nil {
			if alreadyArchivedRel != "" {
				currentArchiveRel = alreadyArchivedRel
				currentArchiveAbs = filepath.Join(m.workspaceRoot, filepath.FromSlash(alreadyArchivedRel))
			} else {
				replaceArchivePath = hadRecordedArchive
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
					currentArchiveAbs = archiveAbs
					currentArchiveRel = archiveRel
					var recErr error
					if replaceArchivePath {
						recErr = m.store.ReplaceContractorArchivePath(ctx, ticketID, archiveGrantIDs, archiveRel)
					} else {
						recErr = m.store.RecordContractorArchivePath(ctx, ticketID, archiveGrantIDs, archiveRel)
					}
					if recErr != nil {
						cleanupErr = recErr
					}
				}
			}
		}

		if cleanupErr == nil {
			if rmErr := removeContractorWorktree(m.workspaceRoot, ticketID, absWT); rmErr != nil {
				cleanupErr = rmErr
			} else {
				result.WorktreeRemoved = true
				if len(archiveGrantIDs) > 0 {
					if recRmErr := m.store.RecordContractorWorktreeRemoved(ctx, ticketID, archiveGrantIDs, currentArchiveRel, "system"); recRmErr != nil {
						cleanupErr = recRmErr
					}
				}
			}
		}
	}

	// Choose the archive path reported in the revocation event strictly scoped
	// to this close action so a recovered archive from an older grant is never
	// stamped onto a newer grant whose worktree check/zip failed.
	var eventArchiveRel string
	var eventArchiveGrantIDs []string
	if currentArchiveRel != "" {
		eventArchiveRel = currentArchiveRel
		result.ArchivePath = currentArchiveAbs
		result.ArchiveRelPath = currentArchiveRel
		if !replaceArchivePath {
			eventArchiveGrantIDs = archiveGrantIDs
		}
	} else if len(archiveGrantIDs) == 0 {
		if len(recoveredGrantIDs) > 0 {
			eventArchiveRel = recoveredArchiveRel
			result.ArchivePath = recoveredArchiveAbs
			result.ArchiveRelPath = recoveredArchiveRel
		} else if len(unfinalizedGrants) > 0 {
			for i := len(unfinalizedGrants) - 1; i >= 0; i-- {
				if unfinalizedGrants[i].ArchivePath != "" {
					eventArchiveRel = unfinalizedGrants[i].ArchivePath
					result.ArchiveRelPath = eventArchiveRel
					result.ArchivePath = filepath.Join(m.workspaceRoot, filepath.FromSlash(eventArchiveRel))
					break
				}
			}
			for _, g := range unfinalizedGrants {
				if closeState.WorktreeRemoved[g.ID] {
					result.WorktreeRemoved = true
					break
				}
			}
		}
	}

	if len(eventGrantIDs) == 0 && !exists && eventArchiveRel == "" && !result.WorktreeRemoved {
		if cleanupErr != nil {
			return RevocationResult{}, cleanupErr
		}
		return RevocationResult{}, fmt.Errorf("%w: no active or pending contractor grants for ticket %q", ErrGrantNotFound, ticketID)
	}

	// Step 3: Append contractor.access_revoked event with eventGrantIDs
	// strictly separate from archiveGrantIDs.
	cleanupErrMsg := ""
	if cleanupErr != nil {
		cleanupErrMsg = cleanupErr.Error()
	}
	ev, finErr := m.store.FinalizeContractorRevocationWithEvent(
		ctx,
		ticketID,
		eventGrantIDs,
		eventArchiveGrantIDs,
		contractorIDs,
		eventArchiveRel,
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
	if err := m.validateGrantState(ctx, grant); err != nil {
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
	if err := m.validateGrantState(ctx, grant); err != nil {
		return store.ContractorGrant{}, err
	}
	return grant, nil
}

func (m *ContractorManager) validateGrantState(ctx context.Context, grant store.ContractorGrant) error {
	switch grant.Status {
	case store.ContractorGrantActive:
		now := m.now().UTC()
		if !now.Before(grant.ExpiresAt) {
			expireCtx := ctx
			if expireCtx == nil {
				expireCtx = context.Background()
			}
			_, _ = m.store.ExpireContractorGrantByID(expireCtx, grant.ID, now, "system")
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
	defer func() {
		_ = os.Remove(tmpPath)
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
	// Atomic no-overwrite publish: os.Link fails with os.ErrExist if an archive
	// already exists at archiveAbs, preventing silent backup replacement.
	if err := os.Link(tmpPath, archiveAbs); err != nil {
		return "", "", fmt.Errorf("territory: publish archive to %q: %w", archiveAbs, err)
	}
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

// shouldPreserveOpenWorktree returns true when an open ticket's most recent
// worktree-owning grant (by activation order) belonged to contractorID and
// expired without closing (archive_path == ""), so same-contractor renewal
// preserves in-progress files while a different contractor cannot inherit them.
func (m *ContractorManager) shouldPreserveOpenWorktree(ctx context.Context, ticketID, contractorID string) (bool, error) {
	grants, err := m.store.ListContractorGrantsByTicketByActivation(ctx, ticketID)
	if err != nil {
		return false, err
	}
	for i := len(grants) - 1; i >= 0; i-- {
		g := grants[i]
		if g.WorktreePath == "" {
			continue
		}
		if g.Status == store.ContractorGrantExpired && g.ArchivePath == "" && g.ContractorID == contractorID {
			return true, nil
		}
		return false, nil
	}
	return false, nil
}

func (m *ContractorManager) rollbackGrantSetup(ctx context.Context, grantID, actor string) error {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	cleanupCtx, cancel := context.WithTimeout(base, 5*time.Second)
	defer cancel()
	rbErr := m.store.RevokeContractorGrantByID(cleanupCtx, grantID, actor, "worktree_setup_failed")
	if errors.Is(rbErr, store.ErrNotFound) {
		return nil
	}
	return rbErr
}

// prepareAndVerifyWorktree verifies grant ownership before touching disk,
// prepares the worktree (preserving open-ticket files on expiry renewal, and
// refusing to wipe non-empty un-archived leftover folders), and re-verifies
// grantID is still active before returning.
func (m *ContractorManager) prepareAndVerifyWorktree(
	ctx context.Context,
	grantID, ticketID, actor string,
	preserveExisting bool,
) (string, store.ContractorGrant, error) {
	before, err := m.store.GetContractorGrant(ctx, grantID)
	if err != nil {
		if rbErr := m.rollbackGrantSetup(ctx, grantID, actor); rbErr != nil {
			return "", store.ContractorGrant{}, errors.Join(err, rbErr)
		}
		return "", store.ContractorGrant{}, err
	}
	if before.Status != store.ContractorGrantActive {
		return "", store.ContractorGrant{}, grantInactiveError(before)
	}

	absWT, err := prepareWorktree(m.workspaceRoot, ticketID, preserveExisting)
	if err != nil {
		if rbErr := m.rollbackGrantSetup(ctx, grantID, actor); rbErr != nil {
			return "", store.ContractorGrant{}, errors.Join(err, rbErr)
		}
		return "", store.ContractorGrant{}, err
	}

	stored, err := m.store.GetContractorGrant(ctx, grantID)
	if err != nil {
		if rbErr := m.rollbackGrantSetup(ctx, grantID, actor); rbErr != nil {
			return "", store.ContractorGrant{}, errors.Join(err, rbErr)
		}
		return "", store.ContractorGrant{}, err
	}
	if stored.Status != store.ContractorGrantActive {
		// Never delete preserved open-ticket files or a grant that expired
		// without being closed/archived (validateGrantState can expire a grant
		// outside lockTicketOperation).
		if !preserveExisting && stored.Status != store.ContractorGrantExpired {
			if _, activeErr := m.store.GetActiveContractorGrantByTicket(ctx, ticketID); errors.Is(activeErr, store.ErrNotFound) {
				_ = removeContractorWorktree(m.workspaceRoot, ticketID, absWT)
			}
		}
		return "", store.ContractorGrant{}, grantInactiveError(stored)
	}
	return absWT, stored, nil
}

func grantInactiveError(grant store.ContractorGrant) error {
	switch grant.Status {
	case store.ContractorGrantRevoked:
		return fmt.Errorf("%w: grant %q was revoked during setup", ErrGrantRevoked, grant.ID)
	case store.ContractorGrantExpired:
		return fmt.Errorf("%w: grant %q expired during setup", ErrGrantExpired, grant.ID)
	default:
		return fmt.Errorf("%w: grant %q is in status %q", ErrInvalidGrant, grant.ID, grant.Status)
	}
}

func prepareWorktree(wsRoot, ticketID string, preserveExisting bool) (string, error) {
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
		if preserveExisting {
			return wtPath, nil
		}
		entries, readErr := os.ReadDir(wtPath)
		if readErr != nil {
			return "", fmt.Errorf("territory: inspect existing contractor worktree %q: %w", wtPath, readErr)
		}
		if len(entries) > 0 {
			return "", fmt.Errorf("territory: refusing to wipe non-empty un-archived contractor worktree %q; run RevokeOnClose first", wtPath)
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

// archiveFileExists reports whether relPath stays strictly inside
// .office/archives/tickets/<ticketID>/, traverses no symlink/irregular path
// components, and refers to an existing regular file on disk.
func archiveFileExists(wsRoot, relPath, ticketID string) bool {
	if strings.TrimSpace(relPath) == "" {
		return false
	}
	cleaned := path.Clean(strings.ReplaceAll(relPath, "\\", "/"))
	prefix := path.Join(".office", "archives", "tickets", ticketID) + "/"
	if !strings.HasPrefix(cleaned, prefix) {
		return false
	}
	parts := strings.Split(cleaned, "/")
	cur := wsRoot
	for i, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			return false
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return false
			}
		} else if !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// findGrantArchive locates a grant-tagged archive zip written for (ticketID, grantID)
// under .office/archives/tickets/<ticketID>/.
func findGrantArchive(wsRoot, ticketID, grantID string) (archiveAbs, archiveRel string, found bool, err error) {
	archiveDir := filepath.Join(wsRoot, ".office", "archives", "tickets", ticketID)
	dirInfo, statErr := os.Lstat(archiveDir)
	if errors.Is(statErr, os.ErrNotExist) {
		return "", "", false, nil
	}
	if statErr != nil {
		return "", "", false, fmt.Errorf("territory: inspect archive dir %q: %w", archiveDir, statErr)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || dirInfo.Mode()&os.ModeIrregular != 0 || !dirInfo.IsDir() {
		return "", "", false, deny("refusing symlink or non-directory archive dir %q", archiveDir)
	}
	entries, readErr := os.ReadDir(archiveDir)
	if readErr != nil {
		return "", "", false, fmt.Errorf("territory: read archive dir %q: %w", archiveDir, readErr)
	}
	prefix := "contractor-" + ticketID + "-"
	suffix := "-" + grantID + ".zip"
	var matches []string
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		full := filepath.Join(archiveDir, name)
		info, lstatErr := os.Lstat(full)
		if lstatErr != nil || !info.Mode().IsRegular() {
			continue
		}
		matches = append(matches, name)
	}
	if len(matches) == 0 {
		return "", "", false, nil
	}
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	name := matches[0]
	return filepath.Join(archiveDir, name), path.Join(".office", "archives", "tickets", ticketID, name), true, nil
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
				if !errors.Is(mkErr, os.ErrExist) {
					return "", fmt.Errorf("territory: create directory %q: %w", next, mkErr)
				}
				info, err = os.Lstat(next)
				if err != nil {
					return "", fmt.Errorf("territory: inspect directory %q after concurrent create: %w", next, err)
				}
			} else {
				cur = next
				continue
			}
		} else if err != nil {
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
