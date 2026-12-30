package handoff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jbrinkman/kairon/internal/store"
)

const (
	qaWorktreesSubdir    = ".qa"
	qaLeaseFileName      = "co-qa-worktree.json"
	qaLeaseKind          = "qa_worktree"
	defaultQALeaseTTL    = 30 * time.Minute
	defaultMergeClaimTTL = 2 * time.Minute
)

// Config configures a handoff Service against a Git repository and SQLite store.
type Config struct {
	RepoRoot          string
	Store             *store.Store
	ScriptsDir        string
	HandoffDir        string
	WorktreesDir      string
	DefaultBaseBranch string
	Env               []string
	IDGenerator       func() string
	Now               func() time.Time
	QALeaseTTL        time.Duration
	MergeClaimTTL     time.Duration
	IsProcessAlive    func(pid int) bool
}

// WorktreeInfo describes a ticket worktree created via worktree-create.sh.
type WorktreeInfo struct {
	TicketID   string
	Path       string
	Branch     string
	BaseBranch string
	BaseGitSHA string
}

// SubmitRequest describes a clean branch submission into the Handoff Tray.
type SubmitRequest struct {
	HandoffID           string
	TicketID            string
	SeatID              string
	Actor               string
	WorktreePath        string
	BaseGitSHA          string
	HeadSHA             string
	SpecVersion         string
	QACheckCmd          string
	StagedArtifactOrURL string
	DiffStat            string
	PreReviewOK         bool
}

// SubmitResult holds the persisted SQLite handoff row, YAML manifest, and event.
type SubmitResult struct {
	Handoff      store.Handoff
	Manifest     Manifest
	ManifestPath string
	Event        store.Event
}

// QAWorktree describes a fresh detached worktree prepared for QA verification.
type QAWorktree struct {
	HandoffID string
	TicketID  string
	HeadSHA   string
	Path      string
	Name      string
	LeaseID   string
	ExpiresAt time.Time
}

type qaLeaseMetadata struct {
	Kind      string    `json:"kind"`
	HandoffID string    `json:"handoff_id"`
	TicketID  string    `json:"ticket_id"`
	HeadSHA   string    `json:"head_sha"`
	OwnerPID  int       `json:"owner_pid"`
	LeaseID   string    `json:"lease_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type registeredWorktree struct {
	Path     string
	HeadSHA  string
	Branch   string
	Detached bool
	Bare     bool
	Locked   bool
	Prunable bool
}

// CEOOverrideRequest records an explicit CEO approval for one exact head_sha.
type CEOOverrideRequest struct {
	ID        string
	TicketID  string
	HandoffID string
	HeadSHA   string
	Actor     string
	Reason    string
}

// MergeOption customizes MergeIfApproved.
type MergeOption func(*mergeOptions)

type mergeOptions struct {
	baseBranch string
	actor      string
}

// WithBaseBranch overrides the merge target branch for MergeIfApproved.
func WithBaseBranch(branch string) MergeOption {
	return func(o *mergeOptions) {
		o.baseBranch = branch
	}
}

// WithMergeActor sets the actor recorded in SQLite events for MergeIfApproved.
func WithMergeActor(actor string) MergeOption {
	return func(o *mergeOptions) {
		o.actor = actor
	}
}

// MergeResult summarizes a completed QA-gated or CEO-overridden merge.
type MergeResult struct {
	TicketID       string
	HandoffID      string
	BaseBranch     string
	HeadSHA        string
	MergeCommitSHA string
	ApprovalSource string // "qa_pass" or "ceo_override"
	VerdictID      string
	OverrideID     string
	OverrideReason string
	Event          store.Event
}

// CleanupReport summarizes leftover worktrees cleaned up safely.
type CleanupReport struct {
	Pruned            bool
	RemovedWorktrees  []string
	RemovedOrphanDirs []string
}

// Service manages Git worktree handoffs, QA verification checkouts, and
// QA-gated merges into the base branch.
type Service struct {
	mu                sync.Mutex
	repoRoot          string
	store             *store.Store
	scriptsDir        string
	handoffDir        string
	worktreesDir      string
	qaWorktreesDir    string
	defaultBaseBranch string
	env               []string
	idGen             func() string
	now               func() time.Time
	qaLeaseTTL        time.Duration
	mergeClaimTTL     time.Duration
	isProcessAlive    func(pid int) bool
}

// NewService constructs a validated handoff Service.
func NewService(cfg Config) (*Service, error) {
	if strings.TrimSpace(cfg.RepoRoot) == "" {
		return nil, fmt.Errorf("%w: repo root is required", ErrInvalidConfig)
	}
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalidConfig)
	}

	absRepo, err := filepath.Abs(cfg.RepoRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve repo root: %v", ErrInvalidConfig, err)
	}
	realRepo, err := filepath.EvalSymlinks(absRepo)
	if err != nil {
		return nil, fmt.Errorf("%w: repo root %q: %v", ErrInvalidConfig, cfg.RepoRoot, err)
	}
	info, err := os.Stat(realRepo)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%w: repo root %q is not a directory", ErrInvalidConfig, cfg.RepoRoot)
	}

	scriptsDir := cfg.ScriptsDir
	if strings.TrimSpace(scriptsDir) == "" {
		scriptsDir = filepath.Join(realRepo, ".kairon", "scripts")
	} else {
		scriptsDir, err = filepath.Abs(scriptsDir)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve scripts dir: %v", ErrInvalidConfig, err)
		}
	}
	for _, script := range []string{"worktree-create.sh", "worktree-merge.sh"} {
		st, statErr := os.Stat(filepath.Join(scriptsDir, script))
		if statErr != nil || st.IsDir() {
			return nil, fmt.Errorf("%w: required script %q not found in %q", ErrInvalidConfig, script, scriptsDir)
		}
	}

	handoffDir := cfg.HandoffDir
	if strings.TrimSpace(handoffDir) == "" {
		handoffDir = filepath.Join(realRepo, ".office", "handoff")
	} else {
		handoffDir, err = filepath.Abs(handoffDir)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve handoff dir: %v", ErrInvalidConfig, err)
		}
	}

	worktreesDir := cfg.WorktreesDir
	if strings.TrimSpace(worktreesDir) == "" {
		worktreesDir = filepath.Join(realRepo, ".worktrees")
	} else {
		worktreesDir, err = filepath.Abs(worktreesDir)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve worktrees dir: %v", ErrInvalidConfig, err)
		}
	}

	defaultBase := strings.TrimSpace(cfg.DefaultBaseBranch)
	if defaultBase == "" {
		defaultBase = "main"
	}
	if err := validateBranchName(defaultBase); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}

	idGen := cfg.IDGenerator
	if idGen == nil {
		idGen = func() string { return defaultIDGenerator("hoff") }
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	leaseTTL := cfg.QALeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = defaultQALeaseTTL
	}
	mergeClaimTTL := cfg.MergeClaimTTL
	if mergeClaimTTL <= 0 {
		mergeClaimTTL = defaultMergeClaimTTL
	}
	aliveFn := cfg.IsProcessAlive
	if aliveFn == nil {
		aliveFn = defaultProcessAlive
	}
	cfg.Store.SetMergeClaimOwnerPolicy(aliveFn, 0)

	var envCopy []string
	if len(cfg.Env) > 0 {
		envCopy = append([]string(nil), cfg.Env...)
	}

	return &Service{
		repoRoot:          realRepo,
		store:             cfg.Store,
		scriptsDir:        scriptsDir,
		handoffDir:        handoffDir,
		worktreesDir:      worktreesDir,
		qaWorktreesDir:    filepath.Join(worktreesDir, qaWorktreesSubdir),
		defaultBaseBranch: defaultBase,
		env:               envCopy,
		idGen:             idGen,
		now:               nowFn,
		qaLeaseTTL:        leaseTTL,
		mergeClaimTTL:     mergeClaimTTL,
		isProcessAlive:    aliveFn,
	}, nil
}

// CreateWorktree creates a ticket worktree via Kairon's worktree-create.sh.
func (s *Service) CreateWorktree(ctx context.Context, ticketID, baseBranch, actor string) (WorktreeInfo, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return WorktreeInfo{}, err
		}
	}
	if err := validateTicketID(ticketID); err != nil {
		return WorktreeInfo{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	branch := strings.TrimSpace(baseBranch)
	if branch == "" {
		if tkt, err := s.store.GetTicket(ctx, ticketID); err == nil && strings.TrimSpace(tkt.BaseBranch) != "" {
			branch = strings.TrimSpace(tkt.BaseBranch)
		} else {
			branch = s.defaultBaseBranch
		}
	}
	if err := validateBranchName(branch); err != nil {
		return WorktreeInfo{}, err
	}

	// Pre-check worktree and branch state before invoking worktree-create.sh so
	// unmerged builder commits on spec/<ticket> are never force-deleted and an
	// already-existing worktree is never mislabeled as a fresh creation.
	targetPath := filepath.Join(s.worktreesDir, ticketID)
	targetCompare := canonicalComparePath(targetPath)
	branchName := ticketBranchName(ticketID)
	branchRef := "refs/heads/" + branchName

	registered, err := s.listRegisteredWorktrees(ctx)
	if err != nil {
		return WorktreeInfo{}, err
	}
	for _, wt := range registered {
		if canonicalComparePath(wt.Path) == targetCompare || wt.Branch == branchRef {
			return WorktreeInfo{}, fmt.Errorf("%w: worktree for ticket %q already exists at %q (branch %q)", ErrWorktreeExists, ticketID, wt.Path, wt.Branch)
		}
	}
	if _, statErr := os.Lstat(targetPath); statErr == nil {
		return WorktreeInfo{}, fmt.Errorf("%w: path %q already exists", ErrWorktreeExists, targetPath)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return WorktreeInfo{}, fmt.Errorf("handoff: inspect worktree path %q: %w", targetPath, statErr)
	}
	if existingSHA, _, revErr := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", branchRef+"^{commit}"); revErr == nil {
		return WorktreeInfo{}, fmt.Errorf("%w: branch %q already exists at %s; refusing to overwrite", ErrWorktreeExists, branchName, strings.TrimSpace(existingSHA))
	} else if ctx != nil && ctx.Err() != nil {
		return WorktreeInfo{}, ctx.Err()
	}

	extraEnv := []string{
		"KAIRON_BASE_BRANCH=" + branch,
		"KAIRON_WORKTREES_DIR=" + s.worktreesDirForScript(),
		"KAIRON_REFUSE_EXISTING_BRANCH=1",
	}
	stdout, stderr, err := s.runScript(ctx, "worktree-create.sh", extraEnv, ticketID)
	_ = stdout
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return WorktreeInfo{}, err
		}
		trimmedStderr := strings.TrimSpace(stderr)
		if strings.Contains(trimmedStderr, "already exists") {
			return WorktreeInfo{}, fmt.Errorf("%w: worktree-create.sh %q failed: %v (%s)", ErrWorktreeExists, ticketID, err, trimmedStderr)
		}
		return WorktreeInfo{}, fmt.Errorf("handoff: worktree-create.sh %q failed: %w (%s)", ticketID, err, trimmedStderr)
	}

	wtPath := targetPath
	headOut, headErr, err := s.runGit(ctx, wtPath, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return WorktreeInfo{}, fmt.Errorf("handoff: resolve worktree base SHA: %w (%s)", err, strings.TrimSpace(headErr))
	}
	baseSHA := strings.TrimSpace(headOut)

	info := WorktreeInfo{
		TicketID:   ticketID,
		Path:       wtPath,
		Branch:     ticketBranchName(ticketID),
		BaseBranch: branch,
		BaseGitSHA: baseSHA,
	}

	eventActor := strings.TrimSpace(actor)
	if eventActor == "" {
		eventActor = "system"
	}
	if _, err := s.store.AppendEvent(ctx, "worktree.created", "ticket", ticketID, eventActor, map[string]string{
		"ticket_id":     info.TicketID,
		"worktree_path": info.Path,
		"branch":        info.Branch,
		"base_branch":   info.BaseBranch,
		"base_git_sha":  info.BaseGitSHA,
	}); err != nil {
		return WorktreeInfo{}, fmt.Errorf("handoff: record worktree.created event: %w", err)
	}

	return info, nil
}

// Submit validates a clean worktree on the ticket's spec branch inside RepoRoot,
// confirms it builds on base_git_sha, reserves the active handoff atomically in
// SQLite, and writes locked handoff.yaml.
func (s *Service) Submit(ctx context.Context, req SubmitRequest) (SubmitResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return SubmitResult{}, err
		}
	}
	if err := validateSubmitRequestFields(req); err != nil {
		return SubmitResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	wtPath := req.WorktreePath
	if strings.TrimSpace(wtPath) == "" {
		wtPath = filepath.Join(s.worktreesDir, req.TicketID)
	}
	info, err := os.Stat(wtPath)
	if err != nil || !info.IsDir() {
		return SubmitResult{}, fmt.Errorf("%w: %q", ErrWorktreeNotFound, wtPath)
	}

	// Verify wtPath belongs to RepoRoot (same git common dir) before touching .office/handoff/.
	repoCommon, err := s.gitCommonDir(ctx, s.repoRoot)
	if err != nil {
		return SubmitResult{}, fmt.Errorf("handoff: resolve repo root git dir: %w", err)
	}
	wtCommon, err := s.gitCommonDir(ctx, wtPath)
	if err != nil {
		return SubmitResult{}, fmt.Errorf("%w: worktree %q is not a git worktree: %v", ErrInvalidInput, wtPath, err)
	}
	if wtCommon != repoCommon {
		return SubmitResult{}, fmt.Errorf("%w: worktree %q does not belong to repository %q", ErrInvalidInput, wtPath, s.repoRoot)
	}

	// Verify wtPath is attached to refs/heads/spec/<ticketID> (never detached or another ticket's branch).
	wantRef := "refs/heads/" + ticketBranchName(req.TicketID)
	symOut, _, symErr := s.runGit(ctx, wtPath, nil, "symbolic-ref", "--quiet", "HEAD")
	if symErr != nil {
		if ctx != nil && ctx.Err() != nil {
			return SubmitResult{}, ctx.Err()
		}
		return SubmitResult{}, fmt.Errorf("%w: worktree %q has detached HEAD; must be checked out on %q", ErrInvalidInput, wtPath, wantRef)
	}
	gotRef := strings.TrimSpace(symOut)
	if gotRef != wantRef {
		return SubmitResult{}, fmt.Errorf("%w: worktree %q is on %q, expected %q", ErrInvalidInput, wtPath, gotRef, wantRef)
	}

	// Verify clean working tree before touching .office/handoff/.
	statusOut, statusErr, err := s.runGit(ctx, wtPath, nil, "status", "--porcelain")
	if err != nil {
		return SubmitResult{}, fmt.Errorf("handoff: git status in %q: %w (%s)", wtPath, err, strings.TrimSpace(statusErr))
	}
	if strings.TrimSpace(statusOut) != "" {
		return SubmitResult{}, fmt.Errorf("%w: %s", ErrDirtyWorktree, strings.TrimSpace(statusOut))
	}

	baseSHA, err := s.resolveCommitSHA(ctx, wtPath, req.BaseGitSHA)
	if err != nil {
		return SubmitResult{}, err
	}
	headOut, headErr, err := s.runGit(ctx, wtPath, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return SubmitResult{}, fmt.Errorf("handoff: resolve HEAD in %q: %w (%s)", wtPath, err, strings.TrimSpace(headErr))
	}
	headSHA := strings.TrimSpace(headOut)
	if strings.TrimSpace(req.HeadSHA) != "" {
		wantHead, err := s.resolveCommitSHA(ctx, wtPath, req.HeadSHA)
		if err != nil {
			return SubmitResult{}, err
		}
		if wantHead != headSHA {
			return SubmitResult{}, fmt.Errorf("%w: requested %s, worktree HEAD is %s", ErrHeadMismatch, wantHead, headSHA)
		}
	}

	// Confirm refs/heads/spec/<ticketID> in RepoRoot resolves to the exact headSHA.
	repoBranchOut, repoBranchErr, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", wantRef+"^{commit}")
	if err != nil {
		return SubmitResult{}, fmt.Errorf("%w: resolve %s in repo root: %v (%s)", ErrInvalidInput, wantRef, err, strings.TrimSpace(repoBranchErr))
	}
	if strings.TrimSpace(repoBranchOut) != headSHA {
		return SubmitResult{}, fmt.Errorf("%w: %s in repo root is %s, worktree HEAD is %s", ErrHeadMismatch, wantRef, strings.TrimSpace(repoBranchOut), headSHA)
	}

	ok, err := s.isAncestor(ctx, wtPath, baseSHA, headSHA)
	if err != nil {
		return SubmitResult{}, err
	}
	if !ok {
		return SubmitResult{}, fmt.Errorf("%w: %s is not an ancestor of %s", ErrNotBasedOnBase, baseSHA, headSHA)
	}

	diffStat := strings.TrimSpace(req.DiffStat)
	if diffStat == "" {
		diffOut, diffErr, err := s.runGit(ctx, wtPath, nil, "diff", "--stat", baseSHA+".."+headSHA)
		if err != nil {
			return SubmitResult{}, fmt.Errorf("handoff: compute diff_stat: %w (%s)", err, strings.TrimSpace(diffErr))
		}
		diffStat = strings.TrimSpace(diffOut)
	}

	handoffID := strings.TrimSpace(req.HandoffID)
	if handoffID == "" {
		handoffID = s.idGen()
	}
	if err := validateSegment("handoff_id", handoffID); err != nil {
		return SubmitResult{}, err
	}

	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = req.SeatID
	}

	manifest := Manifest{
		HandoffID:           handoffID,
		TicketID:            req.TicketID,
		SeatID:              req.SeatID,
		BaseGitSHA:          baseSHA,
		HeadSHA:             headSHA,
		SpecVersion:         strings.TrimSpace(req.SpecVersion),
		QACheckCmd:          strings.TrimSpace(req.QACheckCmd),
		StagedArtifactOrURL: strings.TrimSpace(req.StagedArtifactOrURL),
		DiffStat:            diffStat,
		PreReviewOK:         req.PreReviewOK,
		SubmittedAt:         s.now().UTC(),
	}
	manifestBytes, err := manifest.MarshalYAML()
	if err != nil {
		return SubmitResult{}, err
	}

	// Verify foreign-key targets exist and handoffID is unused before touching SQLite or disk.
	if _, err := s.store.GetTicket(ctx, req.TicketID); err != nil {
		return SubmitResult{}, fmt.Errorf("handoff: lookup ticket %q: %w", req.TicketID, err)
	}
	if _, err := s.store.GetSeat(ctx, req.SeatID); err != nil {
		return SubmitResult{}, fmt.Errorf("handoff: lookup seat %q: %w", req.SeatID, err)
	}
	if _, err := s.store.GetHandoff(ctx, handoffID); err == nil {
		return SubmitResult{}, fmt.Errorf("%w: handoff_id %q already exists", ErrInvalidInput, handoffID)
	} else if !errors.Is(err, store.ErrNotFound) {
		return SubmitResult{}, fmt.Errorf("handoff: check existing handoff %q: %w", handoffID, err)
	}

	// Inspect the full path chain from repoRoot (when handoffDir sits inside it)
	// through .office, .office/handoff, <ticket>, and handoff.yaml for symlinks
	// without creating or mutating anything yet.
	ticketTrayDir := filepath.Join(s.handoffDir, req.TicketID)
	manifestPath := filepath.Join(ticketTrayDir, "handoff.yaml")
	if err := verifyNoSymlinkPathAllowMissing(s.manifestSymlinkRoot(), manifestPath, true); err != nil {
		return SubmitResult{}, err
	}

	// Atomically enforce the single-active-handoff lock, reconcile any crashed
	// incomplete submission whose manifest was never written, supersede prior
	// qa_failed rows, insert the new handoff, and publish handoff.yaml inside
	// ONE immediate SQLite transaction so concurrent Submit calls serialize
	// cleanly and disk failures roll back automatically.
	storedPath := s.storedManifestPath(manifestPath)
	row := store.Handoff{
		ID:                  handoffID,
		TicketID:            req.TicketID,
		SeatID:              req.SeatID,
		BaseGitSHA:          baseSHA,
		HeadSHA:             headSHA,
		SpecVersion:         manifest.SpecVersion,
		QACheckCmd:          manifest.QACheckCmd,
		StagedArtifactOrURL: manifest.StagedArtifactOrURL,
		DiffStat:            manifest.DiffStat,
		HandoffPath:         storedPath,
		Status:              "submitted",
	}

	var (
		wroteManifest bool
		savedPrev     []byte
	)
	canSupersedeIncomplete := func(existing store.Handoff, ticketHandoffs []store.Handoff) (bool, error) {
		existingPath := manifestPath
		if strings.TrimSpace(existing.HandoffPath) != "" {
			existingPath = s.resolveStoredManifestPath(existing.HandoffPath)
		}
		if err := verifyNoSymlinkPathAllowMissing(s.manifestSymlinkRoot(), existingPath, true); err != nil {
			return false, err
		}
		fi, statErr := os.Lstat(existingPath)
		if errors.Is(statErr, os.ErrNotExist) {
			return true, nil
		}
		if statErr != nil {
			return false, fmt.Errorf("handoff: inspect existing manifest %q: %w", existingPath, statErr)
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return false, fmt.Errorf("%w: existing manifest %q is not a regular file", ErrInvalidInput, existingPath)
		}
		onDisk, readErr := ReadManifest(existingPath)
		if readErr != nil {
			return false, nil
		}
		if onDisk.HandoffID != "" && onDisk.HandoffID != existing.ID {
			for _, h := range ticketHandoffs {
				if h.ID == onDisk.HandoffID && h.TicketID == existing.TicketID && h.Status == "superseded" {
					return true, nil
				}
			}
		}
		return false, nil
	}

	beforeCommit := func(supersededIDs []string) error {
		if err := verifyNoSymlinkPathAllowMissing(s.manifestSymlinkRoot(), manifestPath, true); err != nil {
			return err
		}
		// Re-read any existing manifest under the SQLite write lock so archiving
		// and rollback use the exact on-disk state.
		var curPrev []byte
		if fi, statErr := os.Lstat(manifestPath); statErr == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: existing manifest %q is a symlink", ErrInvalidInput, manifestPath)
			}
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("%w: existing manifest %q is not a regular file", ErrInvalidInput, manifestPath)
			}
			data, readErr := os.ReadFile(manifestPath)
			if readErr != nil {
				return fmt.Errorf("handoff: read prior manifest %q: %w", manifestPath, readErr)
			}
			curPrev = data
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("handoff: inspect manifest %q: %w", manifestPath, statErr)
		}
		savedPrev = curPrev

		if len(curPrev) > 0 {
			archiveName := "handoff-orphan-" + handoffID + ".yaml"
			if prevID := parseManifestHandoffID(curPrev); prevID != "" {
				archiveName = "handoff-" + prevID + ".yaml"
			} else if len(supersededIDs) > 0 {
				archiveName = "handoff-" + supersededIDs[len(supersededIDs)-1] + ".yaml"
			}
			prevArchivePath := filepath.Join(ticketTrayDir, archiveName)
			if _, statErr := os.Lstat(prevArchivePath); errors.Is(statErr, os.ErrNotExist) {
				if err := writeManifestAtomic(prevArchivePath, curPrev); err != nil {
					return fmt.Errorf("handoff: archive prior manifest: %w", err)
				}
			}
		}

		if err := writeManifestAtomic(manifestPath, manifestBytes); err != nil {
			if len(curPrev) > 0 {
				_ = writeManifestAtomic(manifestPath, curPrev)
			} else {
				_ = os.Remove(manifestPath)
			}
			return err
		}
		wroteManifest = true
		return nil
	}

	ev, _, err := s.store.SubmitHandoffAtomic(ctx, row, actor, canSupersedeIncomplete, beforeCommit)
	if err != nil {
		if wroteManifest {
			rbCtx, rbCancel := cleanupContext(ctx)
			_, _ = s.store.RollbackHandoffManifest(rbCtx, handoffID, func() error {
				fi, statErr := os.Lstat(manifestPath)
				if statErr != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
					return nil
				}
				cur, readErr := os.ReadFile(manifestPath)
				if readErr != nil || !bytes.Equal(cur, manifestBytes) {
					return nil
				}
				if len(savedPrev) > 0 {
					return writeManifestAtomic(manifestPath, savedPrev)
				}
				if rmErr := os.Remove(manifestPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return rmErr
				}
				return nil
			})
			rbCancel()
		}
		if errors.Is(err, store.ErrConflict) {
			return SubmitResult{}, fmt.Errorf("%w: %v", ErrHandoffLocked, err)
		}
		return SubmitResult{}, fmt.Errorf("handoff: persist handoff row: %w", err)
	}

	persisted, err := s.store.GetHandoff(ctx, handoffID)
	if err == nil {
		row = persisted
	}

	return SubmitResult{
		Handoff:      row,
		Manifest:     manifest,
		ManifestPath: manifestPath,
		Event:        ev,
	}, nil
}

func (s *Service) storedManifestPath(absManifestPath string) string {
	rel, err := filepath.Rel(s.repoRoot, absManifestPath)
	if err == nil && rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return filepath.ToSlash(rel)
	}
	return absManifestPath
}

func validateSubmitRequestFields(req SubmitRequest) error {
	if strings.TrimSpace(req.TicketID) == "" {
		return fmt.Errorf("%w: ticket_id", ErrMissingField)
	}
	if err := validateTicketID(req.TicketID); err != nil {
		return err
	}
	if strings.TrimSpace(req.SeatID) == "" {
		return fmt.Errorf("%w: seat_id", ErrMissingField)
	}
	if strings.TrimSpace(req.BaseGitSHA) == "" {
		return fmt.Errorf("%w: base_git_sha", ErrMissingField)
	}
	if err := validateSHA("base_git_sha", req.BaseGitSHA); err != nil {
		return err
	}
	if strings.TrimSpace(req.HeadSHA) != "" {
		if err := validateSHA("head_sha", req.HeadSHA); err != nil {
			return err
		}
	}
	if strings.TrimSpace(req.SpecVersion) == "" {
		return fmt.Errorf("%w: spec_version", ErrMissingField)
	}
	if strings.TrimSpace(req.QACheckCmd) == "" {
		return fmt.Errorf("%w: qa_check_cmd", ErrMissingField)
	}
	if strings.TrimSpace(req.StagedArtifactOrURL) == "" {
		return fmt.Errorf("%w: staged_artifact_or_url", ErrMissingField)
	}
	return nil
}

func (s *Service) verifyHandoffManifest(h store.Handoff, expectedHeadSHA string) (Manifest, error) {
	if strings.TrimSpace(h.HandoffPath) == "" {
		return Manifest{}, fmt.Errorf("%w: handoff %q has no recorded manifest path", ErrInvalidInput, h.ID)
	}
	manifestAbs := s.resolveStoredManifestPath(h.HandoffPath)
	return s.verifyManifestFileAtPath(manifestAbs, h, expectedHeadSHA)
}

func (s *Service) manifestSymlinkRoot() string {
	rel, err := filepath.Rel(s.repoRoot, s.handoffDir)
	if err == nil && rel != "" && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return s.repoRoot
	}
	return s.handoffDir
}

func (s *Service) verifyManifestFileAtPath(manifestAbs string, h store.Handoff, expectedHeadSHA string) (Manifest, error) {
	// Confirm manifestAbs sits strictly inside s.handoffDir, and walk every
	// segment from s.repoRoot (when handoffDir is inside it) through .office,
	// .office/handoff, <ticket>, and handoff.yaml with os.Lstat.
	rel, err := filepath.Rel(filepath.Clean(s.handoffDir), filepath.Clean(manifestAbs))
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return Manifest{}, fmt.Errorf("%w: manifest path %q escapes handoff root %q", ErrInvalidInput, manifestAbs, s.handoffDir)
	}
	if err := verifyNoSymlinkFileChain(s.manifestSymlinkRoot(), manifestAbs); err != nil {
		return Manifest{}, err
	}
	onDisk, err := ReadManifest(manifestAbs)
	if err != nil {
		return Manifest{}, err
	}
	if onDisk.TicketID != h.TicketID {
		return Manifest{}, fmt.Errorf("%w: manifest ticket_id %q does not match store %q", ErrHeadMismatch, onDisk.TicketID, h.TicketID)
	}
	if onDisk.HeadSHA != expectedHeadSHA {
		return Manifest{}, fmt.Errorf("%w: manifest head_sha %s does not match store %s", ErrHeadMismatch, onDisk.HeadSHA, expectedHeadSHA)
	}
	if onDisk.BaseGitSHA != h.BaseGitSHA {
		return Manifest{}, fmt.Errorf("%w: manifest base_git_sha %s does not match store %s", ErrHeadMismatch, onDisk.BaseGitSHA, h.BaseGitSHA)
	}
	if strings.TrimSpace(h.ID) != "" && strings.TrimSpace(onDisk.HandoffID) != strings.TrimSpace(h.ID) {
		return Manifest{}, fmt.Errorf("%w: manifest handoff_id %q does not match store %q", ErrHeadMismatch, onDisk.HandoffID, h.ID)
	}
	if strings.TrimSpace(h.SeatID) != "" && strings.TrimSpace(onDisk.SeatID) != strings.TrimSpace(h.SeatID) {
		return Manifest{}, fmt.Errorf("%w: manifest seat_id %q does not match store %q", ErrInvalidInput, onDisk.SeatID, h.SeatID)
	}
	if strings.TrimSpace(onDisk.SpecVersion) != strings.TrimSpace(h.SpecVersion) {
		return Manifest{}, fmt.Errorf("%w: manifest spec_version %q does not match store %q", ErrInvalidInput, onDisk.SpecVersion, h.SpecVersion)
	}
	if strings.TrimSpace(onDisk.QACheckCmd) != strings.TrimSpace(h.QACheckCmd) {
		return Manifest{}, fmt.Errorf("%w: manifest qa_check_cmd %q does not match store %q", ErrInvalidInput, onDisk.QACheckCmd, h.QACheckCmd)
	}
	if strings.TrimSpace(onDisk.StagedArtifactOrURL) != strings.TrimSpace(h.StagedArtifactOrURL) {
		return Manifest{}, fmt.Errorf("%w: manifest staged_artifact_or_url %q does not match store %q", ErrInvalidInput, onDisk.StagedArtifactOrURL, h.StagedArtifactOrURL)
	}
	if strings.TrimSpace(onDisk.DiffStat) != strings.TrimSpace(h.DiffStat) {
		return Manifest{}, fmt.Errorf("%w: manifest diff_stat %q does not match store %q", ErrInvalidInput, onDisk.DiffStat, h.DiffStat)
	}
	return onDisk, nil
}

// PrepareQAWorktree checks out the exact head_sha of handoffID in a fresh
// detached Git worktree inside a dedicated QA namespace with ownership lease
// metadata.
func (s *Service) PrepareQAWorktree(ctx context.Context, handoffID string) (QAWorktree, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return QAWorktree{}, err
		}
	}
	if err := validateSegment("handoff_id", handoffID); err != nil {
		return QAWorktree{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	h, err := s.store.GetHandoff(ctx, handoffID)
	if err != nil {
		return QAWorktree{}, fmt.Errorf("handoff: load handoff %q: %w", handoffID, err)
	}
	headSHA, err := s.resolveCommitSHA(ctx, s.repoRoot, h.HeadSHA)
	if err != nil {
		return QAWorktree{}, fmt.Errorf("handoff: verify commit %q for handoff %q: %w", h.HeadSHA, handoffID, err)
	}

	// Fail closed on manifest integrity for active/non-superseded handoffs.
	if h.Status != "superseded" {
		if _, err := s.verifyHandoffManifest(h, headSHA); err != nil {
			return QAWorktree{}, fmt.Errorf("handoff: verify manifest for %q: %w", h.ID, err)
		}
	} else {
		archivePath := filepath.Join(s.handoffDir, h.TicketID, "handoff-"+h.ID+".yaml")
		if err := verifyNoSymlinkPathAllowMissing(s.manifestSymlinkRoot(), archivePath, true); err != nil {
			return QAWorktree{}, fmt.Errorf("handoff: verify archived manifest path for %q: %w", h.ID, err)
		}
		if _, statErr := os.Lstat(archivePath); statErr == nil {
			if _, err := s.verifyManifestFileAtPath(archivePath, h, headSHA); err != nil {
				return QAWorktree{}, fmt.Errorf("handoff: verify archived manifest for %q: %w", h.ID, err)
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return QAWorktree{}, fmt.Errorf("handoff: inspect archived manifest for %q: %w", h.ID, statErr)
		}
	}

	if err := os.MkdirAll(s.qaWorktreesDir, 0o755); err != nil {
		return QAWorktree{}, fmt.Errorf("handoff: create QA worktrees dir: %w", err)
	}

	qaName, qaPath, err := s.allocateFreshQAWorktreePath(handoffID)
	if err != nil {
		return QAWorktree{}, err
	}

	_, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "add", "--detach", qaPath, headSHA)
	if err != nil {
		return QAWorktree{}, fmt.Errorf("handoff: create detached QA worktree at %s: %w (%s)", headSHA, err, strings.TrimSpace(stderr))
	}

	cleanupCreatedQA := func() error {
		cleanCtx, cancel := cleanupContext(ctx)
		defer cancel()
		rmErr := s.forceRemoveWorktreePath(cleanCtx, qaPath)
		var pruneErr error
		if _, pruneStderr, err := s.runGit(cleanCtx, s.repoRoot, nil, "worktree", "prune"); err != nil {
			pruneErr = fmt.Errorf("handoff: prune QA worktree %q: %w (%s)", qaPath, err, strings.TrimSpace(pruneStderr))
		}
		return errors.Join(rmErr, pruneErr)
	}

	checkedOut, revErr, err := s.runGit(ctx, qaPath, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		cleanErr := cleanupCreatedQA()
		return QAWorktree{}, errors.Join(fmt.Errorf("handoff: verify QA worktree HEAD: %w (%s)", err, strings.TrimSpace(revErr)), cleanErr)
	}
	if strings.TrimSpace(checkedOut) != headSHA {
		cleanErr := cleanupCreatedQA()
		return QAWorktree{}, errors.Join(fmt.Errorf("%w: QA worktree HEAD %q != expected %q", ErrHeadMismatch, strings.TrimSpace(checkedOut), headSHA), cleanErr)
	}
	if _, _, symErr := s.runGit(ctx, qaPath, nil, "symbolic-ref", "--quiet", "HEAD"); symErr == nil {
		cleanErr := cleanupCreatedQA()
		return QAWorktree{}, errors.Join(fmt.Errorf("handoff: QA worktree %q is not detached", qaPath), cleanErr)
	} else if ctx != nil && ctx.Err() != nil {
		cleanErr := cleanupCreatedQA()
		return QAWorktree{}, errors.Join(ctx.Err(), cleanErr)
	}

	now := s.now().UTC()
	lease := qaLeaseMetadata{
		Kind:      qaLeaseKind,
		HandoffID: h.ID,
		TicketID:  h.TicketID,
		HeadSHA:   headSHA,
		OwnerPID:  os.Getpid(),
		LeaseID:   defaultIDGenerator("qal"),
		CreatedAt: now,
		ExpiresAt: now.Add(s.qaLeaseTTL),
	}
	if err := s.writeQALeaseMetadata(ctx, qaPath, lease); err != nil {
		cleanErr := cleanupCreatedQA()
		return QAWorktree{}, errors.Join(fmt.Errorf("handoff: record QA worktree lease: %w", err), cleanErr)
	}

	return QAWorktree{
		HandoffID: h.ID,
		TicketID:  h.TicketID,
		HeadSHA:   headSHA,
		Path:      qaPath,
		Name:      qaName,
		LeaseID:   lease.LeaseID,
		ExpiresAt: lease.ExpiresAt,
	}, nil
}

func (s *Service) writeQALeaseMetadata(ctx context.Context, qaPath string, lease qaLeaseMetadata) error {
	wtGitDir, err := s.gitDir(ctx, qaPath)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	return writeManifestAtomic(filepath.Join(wtGitDir, qaLeaseFileName), raw)
}

func (s *Service) readQALeaseMetadata(ctx context.Context, qaPath string) (qaLeaseMetadata, error) {
	wtGitDir, err := s.gitDir(ctx, qaPath)
	if err != nil {
		return qaLeaseMetadata{}, err
	}
	leasePath := filepath.Join(wtGitDir, qaLeaseFileName)
	fi, err := os.Lstat(leasePath)
	if err != nil {
		return qaLeaseMetadata{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return qaLeaseMetadata{}, fmt.Errorf("%w: invalid QA lease metadata file %q", ErrInvalidInput, leasePath)
	}
	raw, err := os.ReadFile(leasePath)
	if err != nil {
		return qaLeaseMetadata{}, err
	}
	var meta qaLeaseMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return qaLeaseMetadata{}, err
	}
	return meta, nil
}

func (s *Service) allocateFreshQAWorktreePath(handoffID string) (string, string, error) {
	baseName := "qa-" + handoffID
	candidate := filepath.Join(s.qaWorktreesDir, baseName)
	if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
		return baseName, candidate, nil
	}
	for range 8 {
		name := defaultIDGenerator(baseName)
		path := filepath.Join(s.qaWorktreesDir, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return name, path, nil
		}
	}
	return "", "", fmt.Errorf("handoff: failed to allocate fresh QA worktree path for %q", handoffID)
}

func (s *Service) resolveStoredManifestPath(stored string) string {
	if filepath.IsAbs(stored) {
		return stored
	}
	return filepath.Join(s.repoRoot, filepath.FromSlash(stored))
}

// RemoveQAWorktree removes a detached QA worktree without touching handoff.yaml history.
func (s *Service) RemoveQAWorktree(ctx context.Context, qaWorktreePath string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if strings.TrimSpace(qaWorktreePath) == "" {
		return fmt.Errorf("%w: qa worktree path is required", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	absTarget, err := filepath.Abs(qaWorktreePath)
	if err != nil {
		return fmt.Errorf("%w: invalid qa worktree path %q: %v", ErrInvalidInput, qaWorktreePath, err)
	}
	if _, inside := childNameInDir(s.qaWorktreesDir, absTarget); !inside {
		return fmt.Errorf("%w: %q is not a QA worktree inside %q", ErrInvalidInput, qaWorktreePath, s.qaWorktreesDir)
	}

	// Verify Git metadata confirms a registered, detached QA worktree with
	// valid co-qa-worktree.json ownership metadata (fail closed otherwise).
	registered, err := s.listRegisteredWorktrees(ctx)
	if err != nil {
		return err
	}
	cleanTarget := canonicalComparePath(absTarget)
	var matched *registeredWorktree
	for i := range registered {
		if canonicalComparePath(registered[i].Path) == cleanTarget {
			wt := registered[i]
			matched = &wt
			break
		}
	}
	if matched == nil {
		return fmt.Errorf("%w: %q is not a registered QA worktree", ErrInvalidInput, qaWorktreePath)
	}
	if !matched.Detached || matched.Branch != "" {
		return fmt.Errorf("%w: %q is attached to branch %q, not a detached QA worktree", ErrInvalidInput, qaWorktreePath, matched.Branch)
	}
	meta, metaErr := s.readQALeaseMetadata(ctx, matched.Path)
	if metaErr != nil {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %q is missing valid QA worktree ownership metadata: %v", ErrInvalidInput, qaWorktreePath, metaErr)
	}
	if meta.Kind != qaLeaseKind {
		return fmt.Errorf("%w: %q does not have QA worktree ownership metadata", ErrInvalidInput, qaWorktreePath)
	}

	if err := s.forceRemoveWorktreePath(ctx, absTarget); err != nil {
		return err
	}
	if _, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "prune"); err != nil {
		return fmt.Errorf("handoff: git worktree prune after removing %q: %w (%s)", absTarget, err, strings.TrimSpace(stderr))
	}
	return nil
}

// RecordCEOOverride logs a CEO override for one exact head_sha.
func (s *Service) RecordCEOOverride(ctx context.Context, req CEOOverrideRequest) (store.Event, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return store.Event{}, err
		}
	}
	if req.Actor != "ceo" {
		return store.Event{}, fmt.Errorf("%w: actor %q cannot record CEO override", ErrCEOOnly, req.Actor)
	}
	if err := validateTicketID(req.TicketID); err != nil {
		return store.Event{}, err
	}
	if err := validateSHA("head_sha", req.HeadSHA); err != nil {
		return store.Event{}, err
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return store.Event{}, fmt.Errorf("%w: override reason is required", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	headSHA, err := s.resolveCommitSHA(ctx, s.repoRoot, req.HeadSHA)
	if err != nil {
		return store.Event{}, err
	}
	overrideID := strings.TrimSpace(req.ID)
	if overrideID == "" {
		overrideID = defaultIDGenerator("ovr")
	}

	ev, err := s.store.RecordCEOOverride(ctx, store.CEOOverride{
		ID:        overrideID,
		TicketID:  req.TicketID,
		HandoffID: strings.TrimSpace(req.HandoffID),
		HeadSHA:   headSHA,
		Actor:     "ceo",
		Reason:    reason,
	}, "ceo")
	if err != nil {
		return store.Event{}, fmt.Errorf("handoff: record CEO override: %w", err)
	}
	return ev, nil
}

// MergeIfApproved merges the exact approved head_sha into base_branch via
// worktree-merge.sh only when SQLite shows an un-vetoed QA PASS or CEO
// override for that exact head_sha. If Git already integrated exact
// active.HeadSHA before a prior crash prevented SQLite persistence, retry
// reconciles and completes SQLite persistence atomically.
func (s *Service) MergeIfApproved(ctx context.Context, ticketID string, opts ...MergeOption) (MergeResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return MergeResult{}, err
		}
	}
	if err := validateTicketID(ticketID); err != nil {
		return MergeResult{}, err
	}

	var opt mergeOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&opt)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		active         store.Handoff
		baseBranch     string
		approvalSource string
		verdictID      string
		overrideID     string
		overrideReason string
		actor          string
	)

	// Phase 1 (short BEGIN IMMEDIATE SQLite tx, zero subprocesses):
	// Verify approval strictly for active.HeadSHA and insert a merge claim so
	// concurrent same-handoff QA FAIL verdicts, same-ticket submissions, and
	// competing merges fail fast with ErrConflict while unrelated SQLite writes
	// proceed unblocked during Git execution.
	claimID := defaultIDGenerator("mcl")
	claim, err := s.store.ClaimHandoffMerge(ctx, ticketID, claimID, os.Getpid(), s.mergeClaimTTL, s.isProcessAlive, func(snap store.MergeSnapshot) (store.MergeClaimDecision, error) {
		branch := strings.TrimSpace(opt.baseBranch)
		if branch == "" {
			branch = strings.TrimSpace(snap.Ticket.BaseBranch)
		}
		if branch == "" {
			branch = s.defaultBaseBranch
		}
		if err := validateBranchName(branch); err != nil {
			return store.MergeClaimDecision{}, err
		}

		var found *store.Handoff
		for i := len(snap.Handoffs) - 1; i >= 0; i-- {
			if snap.Handoffs[i].Status != "superseded" {
				h := snap.Handoffs[i]
				found = &h
				break
			}
		}
		if found == nil {
			return store.MergeClaimDecision{}, fmt.Errorf("%w: ticket %q", ErrNoActiveHandoff, ticketID)
		}
		if found.Status == "merged" {
			return store.MergeClaimDecision{}, fmt.Errorf("%w: ticket %q handoff %q is already merged", ErrHandoffLocked, ticketID, found.ID)
		}

		var (
			exactPassVerdict *store.QAVerdict
			hasExactFail     bool
			hasStalePass     bool
			exactOverride    *store.CEOOverride
			hasStaleOverride bool
		)
		for i := range snap.Verdicts {
			v := snap.Verdicts[i]
			if v.HeadSHA == found.HeadSHA && v.HandoffID == found.ID {
				switch v.Verdict {
				case "FAIL":
					hasExactFail = true
				case "PASS":
					cp := v
					exactPassVerdict = &cp
				}
			} else if v.Verdict == "PASS" {
				hasStalePass = true
			}
		}
		for i := range snap.Overrides {
			o := snap.Overrides[i]
			if o.Actor != "ceo" || strings.TrimSpace(o.Reason) == "" {
				continue
			}
			if o.HeadSHA == found.HeadSHA && (o.HandoffID == "" || o.HandoffID == found.ID) {
				cp := o
				exactOverride = &cp
			} else {
				hasStaleOverride = true
			}
		}

		var (
			src     string
			vID     string
			ovrID   string
			ovrWhy  string
			actName string
		)
		switch {
		case found.Status != "qa_failed" && !hasExactFail && exactPassVerdict != nil:
			src = "qa_pass"
			vID = exactPassVerdict.ID
		case exactOverride != nil:
			src = "ceo_override"
			ovrID = exactOverride.ID
			ovrWhy = exactOverride.Reason
		case found.Status == "qa_failed" || hasExactFail:
			return store.MergeClaimDecision{}, fmt.Errorf("%w: %w: ticket %q at %s", ErrMergeNotApproved, ErrQAVetoed, ticketID, found.HeadSHA)
		case hasStalePass || hasStaleOverride:
			return store.MergeClaimDecision{}, fmt.Errorf("%w: %w: ticket %q has approval only for an older head_sha, not %s", ErrMergeNotApproved, ErrStaleApproval, ticketID, found.HeadSHA)
		default:
			return store.MergeClaimDecision{}, fmt.Errorf("%w: ticket %q at %s has no QA PASS verdict or CEO override", ErrMergeNotApproved, ticketID, found.HeadSHA)
		}

		actName = strings.TrimSpace(opt.actor)
		if actName == "" {
			if src == "ceo_override" {
				actName = "ceo"
			} else {
				actName = "merge-service"
			}
		}

		active = *found
		baseBranch = branch
		approvalSource = src
		verdictID = vID
		overrideID = ovrID
		overrideReason = ovrWhy
		actor = actName

		return store.MergeClaimDecision{
			HandoffID: found.ID,
			Actor:     actName,
		}, nil
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return MergeResult{}, fmt.Errorf("%w: %v", ErrHandoffLocked, err)
		}
		return MergeResult{}, err
	}

	// Keep the merge claim alive throughout the Git phase via a bounded
	// background lease-renewal goroutine so long merges never lose exclusivity
	// past MergeClaimTTL. The goroutine is always stopped and joined before
	// FinalizeHandoffMerge or ReleaseHandoffMergeClaim runs.
	renewParent := context.Background()
	if ctx != nil {
		renewParent = context.WithoutCancel(ctx)
	}
	mergeExecParent := ctx
	if mergeExecParent == nil {
		mergeExecParent = context.Background()
	}
	mergeExecCtx, cancelMergeExec := context.WithCancel(mergeExecParent)
	defer cancelMergeExec()

	renewCtx, cancelRenew := context.WithCancel(renewParent)
	renewDone := make(chan struct{})
	var (
		renewMu       sync.Mutex
		renewLostErr  error
		stopRenewOnce sync.Once
	)
	recordRenewLoss := func(err error) {
		renewMu.Lock()
		if renewLostErr == nil {
			renewLostErr = err
		}
		renewMu.Unlock()
		// Abort the running merge script (and its process tree) immediately
		// when claim ownership is lost.
		cancelMergeExec()
	}
	getRenewLoss := func() error {
		renewMu.Lock()
		defer renewMu.Unlock()
		return renewLostErr
	}
	renewInterval := mergeClaimRenewInterval(s.mergeClaimTTL)
	renewTimeout := s.mergeClaimTTL
	if renewTimeout > 5*time.Second {
		renewTimeout = 5 * time.Second
	}
	retryBase := mergeClaimRenewRetryBackoff(renewInterval)
	go func() {
		defer close(renewDone)
		timer := time.NewTimer(renewInterval)
		defer timer.Stop()
		consecutiveErrs := 0
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-timer.C:
				tickCtx, tickCancel := context.WithTimeout(renewCtx, renewTimeout)
				_, err := s.store.RenewHandoffMergeClaim(tickCtx, ticketID, active.ID, claim.ClaimID, s.mergeClaimTTL)
				tickCancel()
				if err != nil {
					if renewCtx.Err() != nil {
						return
					}
					if errors.Is(err, store.ErrConflict) {
						recordRenewLoss(fmt.Errorf("%w: %v", ErrHandoffLocked, err))
						return
					}
					consecutiveErrs++
					backoff := retryBase
					for i := 1; i < consecutiveErrs && backoff < renewInterval; i++ {
						backoff *= 2
					}
					if backoff > renewInterval {
						backoff = renewInterval
					}
					timer.Reset(backoff)
					continue
				}
				consecutiveErrs = 0
				timer.Reset(renewInterval)
			}
		}
	}()
	stopRenewer := func() {
		stopRenewOnce.Do(func() {
			cancelRenew()
			<-renewDone
		})
	}
	defer stopRenewer()

	finalized := false
	releaseClaim := func(opErr error) error {
		stopRenewer()
		if finalized {
			return opErr
		}
		cleanCtx, cancel := cleanupContext(ctx)
		defer cancel()
		if relErr := s.store.ReleaseHandoffMergeClaim(cleanCtx, ticketID, claim.HandoffID, claim.ClaimID); relErr != nil {
			return errors.Join(opErr, fmt.Errorf("handoff: release merge claim %q: %w", claim.ClaimID, relErr))
		}
		return opErr
	}

	// Execute manifest verification and Git operations outside any SQLite
	// transaction so unrelated writers never block on Git I/O or hooks.
	if _, err := s.verifyHandoffManifest(active, active.HeadSHA); err != nil {
		return MergeResult{}, releaseClaim(fmt.Errorf("%w: %w", ErrMergeNotApproved, err))
	}

	baseRef := "refs/heads/" + baseBranch
	if _, baseRefErr, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", baseRef+"^{commit}"); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return MergeResult{}, releaseClaim(ctx.Err())
		}
		return MergeResult{}, releaseClaim(fmt.Errorf("%w: local base branch %q (%s) does not exist (%s)", ErrInvalidInput, baseBranch, baseRef, strings.TrimSpace(baseRefErr)))
	}

	// Post-merge crash recovery & already-integrated detection:
	// First check for an existing merge commit on baseBranch whose second
	// parent is exact active.HeadSHA; if none, check whether active.HeadSHA
	// is already an ancestor of baseRef (fast-forward, another integration
	// path, or head == base). Any worktree/branch retirement is deferred until
	// AFTER FinalizeHandoffMerge succeeds so failed finalization never deletes
	// builder state.
	needRetire := false
	mergeCommitSHA, err := s.findExistingMergeCommit(ctx, baseBranch, active.BaseGitSHA, active.HeadSHA)
	if err != nil {
		return MergeResult{}, releaseClaim(err)
	}
	if mergeCommitSHA != "" {
		needRetire = true
	} else {
		alreadyIntegrated, ancErr := s.isAncestor(ctx, s.repoRoot, active.HeadSHA, baseRef)
		if ancErr != nil {
			return MergeResult{}, releaseClaim(ancErr)
		}
		if alreadyIntegrated {
			// Even when active.HeadSHA is already an ancestor of baseRef,
			// verify refs/heads/spec/<ticket> (if still present) has not
			// moved past active.HeadSHA to an unapproved commit.
			branchName := ticketBranchName(ticketID)
			branchRef := "refs/heads/" + branchName
			if branchOut, _, revErr := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", branchRef+"^{commit}"); revErr == nil {
				branchHead := strings.TrimSpace(branchOut)
				if branchHead != active.HeadSHA {
					return MergeResult{}, releaseClaim(fmt.Errorf("%w: %w: branch %q is at %s, handoff %q is at %s", ErrMergeNotApproved, ErrHeadMismatch, branchName, branchHead, active.ID, active.HeadSHA))
				}
			} else if ctx != nil && ctx.Err() != nil {
				return MergeResult{}, releaseClaim(ctx.Err())
			}
			mergeCommitSHA = active.HeadSHA
			needRetire = true
		}
	}

	if mergeCommitSHA == "" {
		// Serialize all merges sharing repoRoot across tickets, Service
		// instances, and OS processes from base-branch checkout through
		// post-merge HEAD verification.
		unlockRepo, lockErr := s.acquireRepoMergeLock(mergeExecCtx)
		if lockErr != nil {
			if lostErr := getRenewLoss(); lostErr != nil {
				return MergeResult{}, releaseClaim(lostErr)
			}
			return MergeResult{}, releaseClaim(lockErr)
		}
		releaseRepoAndClaim := func(opErr error) error {
			unlockRepo()
			return releaseClaim(opErr)
		}
		if lostErr := getRenewLoss(); lostErr != nil {
			return MergeResult{}, releaseRepoAndClaim(lostErr)
		}

		// Verify the ticket branch exists and its exact tip matches active.HeadSHA.
		branchName := ticketBranchName(ticketID)
		branchOut, branchErr, err := s.runGit(mergeExecCtx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+branchName+"^{commit}")
		if err != nil {
			if lostErr := getRenewLoss(); lostErr != nil {
				return MergeResult{}, releaseRepoAndClaim(lostErr)
			}
			if ctx != nil && ctx.Err() != nil {
				return MergeResult{}, releaseRepoAndClaim(ctx.Err())
			}
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: branch %q not found (%s): %w", ErrWorktreeNotFound, branchName, strings.TrimSpace(branchErr), err))
		}
		branchHead := strings.TrimSpace(branchOut)
		if branchHead != active.HeadSHA {
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: %w: branch %q is at %s, handoff %q is at %s", ErrMergeNotApproved, ErrHeadMismatch, branchName, branchHead, active.ID, active.HeadSHA))
		}

		// Ensure repoRoot working tree is clean and checked out on local baseRef
		// before calling worktree-merge.sh pinned to exact active.HeadSHA.
		if err := s.checkRepoRootClean(mergeExecCtx); err != nil {
			if lostErr := getRenewLoss(); lostErr != nil {
				return MergeResult{}, releaseRepoAndClaim(lostErr)
			}
			return MergeResult{}, releaseRepoAndClaim(err)
		}

		curRefOut, _, curRefErr := s.runGit(mergeExecCtx, s.repoRoot, nil, "symbolic-ref", "--quiet", "HEAD")
		if curRefErr != nil || strings.TrimSpace(curRefOut) != baseRef {
			if lostErr := getRenewLoss(); lostErr != nil {
				return MergeResult{}, releaseRepoAndClaim(lostErr)
			}
			if _, coErr, err := s.runGit(mergeExecCtx, s.repoRoot, nil, "checkout", "--quiet", baseBranch); err != nil {
				if lostErr := getRenewLoss(); lostErr != nil {
					return MergeResult{}, releaseRepoAndClaim(lostErr)
				}
				return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("handoff: checkout base branch %q: %w (%s)", baseBranch, err, strings.TrimSpace(coErr)))
			}
		}

		// Re-verify HEAD is attached to exact local refs/heads/<baseBranch> (never detached).
		verifiedRefOut, verifiedRefErr, err := s.runGit(mergeExecCtx, s.repoRoot, nil, "symbolic-ref", "--quiet", "HEAD")
		if err != nil || strings.TrimSpace(verifiedRefOut) != baseRef {
			if lostErr := getRenewLoss(); lostErr != nil {
				return MergeResult{}, releaseRepoAndClaim(lostErr)
			}
			if ctx != nil && ctx.Err() != nil {
				return MergeResult{}, releaseRepoAndClaim(ctx.Err())
			}
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: repo HEAD is %q, expected %q (%s)", ErrInvalidInput, strings.TrimSpace(verifiedRefOut), baseRef, strings.TrimSpace(verifiedRefErr)))
		}

		preMergeOut, preMergeErr, err := s.runGit(mergeExecCtx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", baseRef+"^{commit}")
		if err != nil {
			if lostErr := getRenewLoss(); lostErr != nil {
				return MergeResult{}, releaseRepoAndClaim(lostErr)
			}
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("handoff: resolve pre-merge HEAD on %q: %w (%s)", baseBranch, err, strings.TrimSpace(preMergeErr)))
		}
		preMergeHead := strings.TrimSpace(preMergeOut)

		// Abort BEFORE the irreversible Git merge if background renewal detected
		// claim loss or if a synchronous pre-merge claim renewal fails.
		if lostErr := getRenewLoss(); lostErr != nil {
			return MergeResult{}, releaseRepoAndClaim(lostErr)
		}
		if _, err := s.store.RenewHandoffMergeClaim(ctx, ticketID, active.ID, claim.ClaimID, s.mergeClaimTTL); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: %v", ErrHandoffLocked, err))
			}
			return MergeResult{}, releaseRepoAndClaim(err)
		}

		extraEnv := []string{
			"KAIRON_WORKTREES_DIR=" + s.worktreesDirForScript(),
			"KAIRON_MERGE_SHA=" + active.HeadSHA,
		}
		mergeOut, mergeErr, err := s.runScript(mergeExecCtx, "worktree-merge.sh", extraEnv, ticketID)
		if err != nil {
			// A canceled/killed worktree-merge.sh cannot run its own `git merge --abort`.
			// Clean up any in-progress merge (MERGE_HEAD present) while the repo lock is
			// still held so later merges are not blocked. When MERGE_HEAD is absent we
			// cannot prove the merge created dirty/staged edits (even on cancel), so
			// always pass allowNoMergeHeadReset=false to preserve edits and report that
			// manual recovery is needed.
			abortErr := s.abortInProgressMerge(ctx, preMergeHead, false)
			var retErr error
			if lostErr := getRenewLoss(); lostErr != nil {
				retErr = lostErr
			} else if ctx != nil && ctx.Err() != nil {
				retErr = err
			} else {
				detail := strings.TrimSpace(mergeErr)
				if detail == "" {
					detail = strings.TrimSpace(mergeOut)
				}
				retErr = fmt.Errorf("%w: worktree-merge.sh %q failed: %v (%s)", ErrMergeConflict, ticketID, err, detail)
			}
			if abortErr != nil {
				retErr = errors.Join(retErr, abortErr)
			}
			return MergeResult{}, releaseRepoAndClaim(retErr)
		}

		postRefOut, postRefErr, err := s.runGit(ctx, s.repoRoot, nil, "symbolic-ref", "--quiet", "HEAD")
		if err != nil || strings.TrimSpace(postRefOut) != baseRef {
			if ctx != nil && ctx.Err() != nil {
				return MergeResult{}, releaseRepoAndClaim(ctx.Err())
			}
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: post-merge HEAD is %q, expected %q (%s)", ErrMergeConflict, strings.TrimSpace(postRefOut), baseRef, strings.TrimSpace(postRefErr)))
		}

		mergeHeadOut, mergeHeadErr, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		if err != nil {
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("handoff: resolve merge commit SHA: %w (%s)", err, strings.TrimSpace(mergeHeadErr)))
		}
		mergeCommitSHA = strings.TrimSpace(mergeHeadOut)

		// Verify refs/heads/<baseBranch> itself moved to mergeCommitSHA.
		baseAfterOut, baseAfterErr, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", baseRef+"^{commit}")
		if err != nil || strings.TrimSpace(baseAfterOut) != mergeCommitSHA {
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: %w: %s is at %q, expected merge commit %s (%s)", ErrMergeConflict, ErrHeadMismatch, baseRef, strings.TrimSpace(baseAfterOut), mergeCommitSHA, strings.TrimSpace(baseAfterErr)))
		}

		// Verify the merge commit integrated exact active.HeadSHA as HEAD^2 on top of preMergeHead.
		parent1Out, parent1Err, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", mergeCommitSHA+"^1^{commit}")
		if err != nil || strings.TrimSpace(parent1Out) != preMergeHead {
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: %w: merge commit %s first parent %q != pre-merge %s (%s)", ErrMergeConflict, ErrHeadMismatch, mergeCommitSHA, strings.TrimSpace(parent1Out), preMergeHead, strings.TrimSpace(parent1Err)))
		}
		parent2Out, parent2Err, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", mergeCommitSHA+"^2^{commit}")
		if err != nil || strings.TrimSpace(parent2Out) != active.HeadSHA {
			return MergeResult{}, releaseRepoAndClaim(fmt.Errorf("%w: %w: merge commit %s second parent %q != approved %s (%s)", ErrMergeConflict, ErrHeadMismatch, mergeCommitSHA, strings.TrimSpace(parent2Out), active.HeadSHA, strings.TrimSpace(parent2Err)))
		}

		unlockRepo()
	}

	// Stop and join the lease-renewal goroutine before Phase 2 finalization.
	stopRenewer()

	// Phase 2 (short BEGIN IMMEDIATE SQLite tx, zero subprocesses):
	// Atomically delete the merge claim, mark handoff merged, and append
	// handoff.status_changed + merge.completed events.
	mergePayload := map[string]string{
		"ticket_id":        ticketID,
		"handoff_id":       active.ID,
		"base_branch":      baseBranch,
		"head_sha":         active.HeadSHA,
		"merge_commit_sha": mergeCommitSHA,
		"approval_source":  approvalSource,
		"verdict_id":       verdictID,
		"override_id":      overrideID,
		"override_reason":  overrideReason,
	}
	ev, err := s.store.FinalizeHandoffMerge(ctx, ticketID, active.ID, claim.ClaimID, actor, approvalSource == "qa_pass", mergePayload)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			errMsg := err.Error()
			if mergeCommitSHA != "" && (strings.Contains(errMsg, "qa_failed") || strings.Contains(errMsg, "QA FAIL")) {
				return MergeResult{}, releaseClaim(fmt.Errorf("%w: %w: base branch %q already contains merge commit %s (%v)", ErrHandoffLocked, ErrQAVetoed, baseBranch, mergeCommitSHA, err))
			}
			if mergeCommitSHA != "" {
				return MergeResult{}, releaseClaim(fmt.Errorf("%w: base branch %q already contains merge commit %s (%v)", ErrHandoffLocked, baseBranch, mergeCommitSHA, err))
			}
			return MergeResult{}, releaseClaim(fmt.Errorf("%w: %v", ErrHandoffLocked, err))
		}
		return MergeResult{}, releaseClaim(err)
	}
	finalized = true

	result := MergeResult{
		TicketID:       ticketID,
		HandoffID:      active.ID,
		BaseBranch:     baseBranch,
		HeadSHA:        active.HeadSHA,
		MergeCommitSHA: mergeCommitSHA,
		ApprovalSource: approvalSource,
		VerdictID:      verdictID,
		OverrideID:     overrideID,
		OverrideReason: overrideReason,
		Event:          ev,
	}

	if needRetire {
		retireCtx, cancelRetire := cleanupContext(ctx)
		defer cancelRetire()
		if retireErr := s.retireMergedBranchAndWorktree(retireCtx, ticketID, active.HeadSHA); retireErr != nil {
			return result, retireErr
		}
	}

	return result, nil
}

func mergeClaimRenewRetryBackoff(renewInterval time.Duration) time.Duration {
	backoff := renewInterval / 4
	if backoff < 2*time.Millisecond {
		backoff = 2 * time.Millisecond
	}
	if backoff > 100*time.Millisecond {
		backoff = 100 * time.Millisecond
	}
	if backoff > renewInterval {
		return renewInterval
	}
	return backoff
}

func mergeClaimRenewInterval(ttl time.Duration) time.Duration {
	interval := ttl / 3
	if interval < 5*time.Millisecond {
		interval = 5 * time.Millisecond
	}
	if interval >= ttl {
		if half := ttl / 2; half > 0 {
			return half
		}
		return time.Millisecond
	}
	return interval
}

// retireMergedBranchAndWorktree safely removes a clean, unlocked builder
// worktree attached to refs/heads/spec/<ticketID> at expectedSHA, then runs
// atomic compare-and-delete on refs/heads/spec/<ticketID> and prunes stale
// worktree metadata. Dirty, locked, or concurrently advanced worktrees and
// branches are preserved without failing the merge.
func (s *Service) retireMergedBranchAndWorktree(ctx context.Context, ticketID, expectedSHA string) error {
	branchRef := "refs/heads/" + ticketBranchName(ticketID)
	branchOut, _, revErr := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", branchRef+"^{commit}")
	if revErr != nil {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		// Branch already deleted; still prune any stale worktree entries.
		if _, stderr, pruneErr := s.runGit(ctx, s.repoRoot, nil, "worktree", "prune"); pruneErr != nil {
			return fmt.Errorf("handoff: git worktree prune after retiring %q: %w (%s)", ticketID, pruneErr, strings.TrimSpace(stderr))
		}
		return nil
	}
	if strings.TrimSpace(branchOut) != expectedSHA {
		return nil
	}

	registered, err := s.listRegisteredWorktrees(ctx)
	if err != nil {
		return err
	}
	targetCompare := canonicalComparePath(filepath.Join(s.worktreesDir, ticketID))
	var matched *registeredWorktree
	for i := range registered {
		wt := registered[i]
		if wt.Branch == branchRef || canonicalComparePath(wt.Path) == targetCompare {
			cp := wt
			matched = &cp
			break
		}
	}

	if matched != nil {
		if matched.Locked || matched.Branch != branchRef {
			return nil
		}
		if !s.isCleanWorktreeAtHead(ctx, matched.Path, expectedSHA) {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		// Remove the clean unlocked builder worktree FIRST while refs/heads/<branch>
		// remains attached so any concurrent builder commit advances the branch and
		// is preserved by the subsequent atomic compare-and-delete.
		removed, rmErr := s.removeCleanWorktreePath(ctx, matched.Path)
		if rmErr != nil {
			return rmErr
		}
		if !removed {
			return nil
		}
	}

	// Atomic compare-and-delete: fails without losing commits if refs/heads/<branch>
	// advanced concurrently past expectedSHA.
	if _, _, delErr := s.runGit(ctx, s.repoRoot, nil, "update-ref", "--no-deref", "-d", branchRef, expectedSHA); delErr != nil {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if _, stderr, pruneErr := s.runGit(ctx, s.repoRoot, nil, "worktree", "prune"); pruneErr != nil {
		return fmt.Errorf("handoff: git worktree prune after retiring %q: %w (%s)", ticketID, pruneErr, strings.TrimSpace(stderr))
	}
	return nil
}

// findExistingMergeCommit searches refs/heads/<baseBranch> for a merge commit
// whose second parent is exact headSHA (proving that exact approved commit was
// already merged into baseBranch).
func (s *Service) findExistingMergeCommit(ctx context.Context, baseBranch, baseGitSHA, headSHA string) (string, error) {
	revRange := "refs/heads/" + baseBranch
	if baseGitSHA != "" {
		if _, _, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", baseGitSHA+"^{commit}"); err == nil {
			revRange = baseGitSHA + "..refs/heads/" + baseBranch
		}
	}
	out, stderr, err := s.runGit(ctx, s.repoRoot, nil, "rev-list", "--merges", "--first-parent", "--parents", revRange)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("handoff: inspect merge history on %q: %w (%s)", baseBranch, err, strings.TrimSpace(stderr))
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[2] == headSHA {
			return fields[0], nil
		}
	}
	return "", nil
}

func (s *Service) checkRepoRootClean(ctx context.Context) error {
	out, stderr, err := s.runGit(ctx, s.repoRoot, nil, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("handoff: git status in repo root: %w (%s)", err, strings.TrimSpace(stderr))
	}

	ignoredPrefixes := []string{".office/", ".worktrees/"}
	for _, dir := range []string{s.handoffDir, s.worktreesDir} {
		rel, relErr := filepath.Rel(s.repoRoot, dir)
		if relErr == nil && rel != "" && rel != "." && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			slash := strings.TrimSuffix(filepath.ToSlash(rel), "/") + "/"
			ignoredPrefixes = append(ignoredPrefixes, slash)
		}
	}

	isIgnoredRuntimePath := func(path string) bool {
		for _, prefix := range ignoredPrefixes {
			if path == prefix || strings.HasPrefix(path, prefix) {
				return true
			}
		}
		return false
	}

	var dirty []string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "?? ") {
			path := strings.TrimSpace(strings.TrimPrefix(line, "?? "))
			if isIgnoredRuntimePath(path) {
				continue
			}
		}
		dirty = append(dirty, line)
	}
	if len(dirty) > 0 {
		return fmt.Errorf("%w: repo root has uncommitted changes: %s", ErrDirtyWorktree, strings.Join(dirty, "; "))
	}
	return nil
}

// CleanupWorktrees safely removes stale QA, clean merged, orphan, and prunable
// worktrees left by crashed processes without deleting active builder checkouts,
// active QA runs, or handoff.yaml history.
func (s *Service) CleanupWorktrees(ctx context.Context) (CleanupReport, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return CleanupReport{}, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var report CleanupReport
	if _, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "prune", "--expire=now"); err != nil {
		return report, fmt.Errorf("handoff: git worktree prune: %w (%s)", err, strings.TrimSpace(stderr))
	}
	report.Pruned = true

	registered, err := s.listRegisteredWorktrees(ctx)
	if err != nil {
		return report, err
	}

	keptBuilder := make(map[string]bool)
	keptQA := make(map[string]bool)

	for _, wt := range registered {
		if qaName, insideQA := childNameInDir(s.qaWorktreesDir, wt.Path); insideQA {
			if !wt.Detached || wt.Branch != "" {
				keptQA[qaName] = true
				continue
			}
			stale, checkErr := s.isQAWorktreeStale(ctx, wt)
			if checkErr != nil {
				return report, checkErr
			}
			if !stale {
				keptQA[qaName] = true
				continue
			}
			if err := s.forceRemoveWorktreePath(ctx, wt.Path); err != nil {
				return report, err
			}
			report.RemovedWorktrees = append(report.RemovedWorktrees, wt.Path)
			continue
		}

		name, inside := childNameInDir(s.worktreesDir, wt.Path)
		if !inside {
			continue
		}

		// Never classify builder worktrees by directory prefix (e.g., qa-* ticket IDs).
		// Always skip git-locked builder worktrees. Only clean up an unlocked builder
		// worktree if its latest non-superseded handoff is merged, the working tree
		// has no uncommitted changes, and HEAD still matches the merged SHA.
		if wt.Locked {
			keptBuilder[name] = true
			continue
		}

		handoffs, listErr := s.store.ListHandoffsByTicket(ctx, name)
		if listErr != nil {
			return report, fmt.Errorf("handoff: list handoffs for worktree %q: %w", name, listErr)
		}

		shouldRemove := false
		for i := len(handoffs) - 1; i >= 0; i-- {
			if handoffs[i].Status == "superseded" {
				continue
			}
			if handoffs[i].Status == "merged" {
				if s.isCleanWorktreeAtHead(ctx, wt.Path, handoffs[i].HeadSHA) {
					shouldRemove = true
				}
			}
			break
		}

		if !shouldRemove {
			keptBuilder[name] = true
			continue
		}

		removed, rmErr := s.removeCleanWorktreePath(ctx, wt.Path)
		if rmErr != nil {
			return report, rmErr
		}
		if !removed {
			keptBuilder[name] = true
			continue
		}
		report.RemovedWorktrees = append(report.RemovedWorktrees, wt.Path)
	}

	if err := s.sweepOrphanEntries(s.worktreesDir, keptBuilder, qaWorktreesSubdir, &report); err != nil {
		return report, err
	}
	if err := s.sweepOrphanEntries(s.qaWorktreesDir, keptQA, "", &report); err != nil {
		return report, err
	}

	if _, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "prune", "--expire=now"); err != nil {
		return report, fmt.Errorf("handoff: final git worktree prune: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return report, nil
}

func (s *Service) isQAWorktreeStale(ctx context.Context, wt registeredWorktree) (bool, error) {
	if !wt.Detached || wt.Branch != "" {
		return false, nil
	}
	meta, err := s.readQALeaseMetadata(ctx, wt.Path)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return false, ctx.Err()
		}
		// Fail closed: never delete a detached worktree without confirmed QA
		// ownership metadata (also prevents racing with concurrent PrepareQAWorktree).
		return false, nil
	}
	if meta.Kind != qaLeaseKind {
		return false, nil
	}
	// Preserve active QA worktrees whenever the recorded owner process is still
	// alive (or liveness is inconclusive), even past the lease TTL.
	if meta.OwnerPID > 0 && s.isProcessAlive(meta.OwnerPID) {
		return false, nil
	}
	// Owner PID is dead (or unset). Require either a terminal handoff status
	// (merged/superseded) or lease expiry (now >= ExpiresAt) before reaping so
	// a short-lived PrepareQAWorktree caller handing off to a QA worker keeps
	// its checkout protected for the lease window.
	if meta.HandoffID != "" {
		h, getErr := s.store.GetHandoff(ctx, meta.HandoffID)
		if getErr == nil {
			if h.Status == "merged" || h.Status == "superseded" {
				return true, nil
			}
		} else if !errors.Is(getErr, store.ErrNotFound) {
			return false, fmt.Errorf("handoff: inspect handoff %q during cleanup: %w", meta.HandoffID, getErr)
		}
	}
	if !meta.ExpiresAt.IsZero() && !s.now().UTC().Before(meta.ExpiresAt.UTC()) {
		return true, nil
	}
	return false, nil
}

func (s *Service) isCleanWorktreeAtHead(ctx context.Context, wtPath, expectedHeadSHA string) bool {
	statusOut, _, err := s.runGit(ctx, wtPath, nil, "status", "--porcelain")
	if err != nil || strings.TrimSpace(statusOut) != "" {
		return false
	}
	if expectedHeadSHA == "" {
		return true
	}
	headOut, _, err := s.runGit(ctx, wtPath, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return false
	}
	return strings.TrimSpace(headOut) == expectedHeadSHA
}

func (s *Service) sweepOrphanEntries(dir string, kept map[string]bool, skipName string, report *CleanupReport) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("handoff: read worktrees dir %q: %w", dir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == skipName || kept[name] {
			continue
		}
		full := filepath.Join(dir, name)
		fi, statErr := os.Lstat(full)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return fmt.Errorf("handoff: stat orphan worktree %q: %w", full, statErr)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			if rmErr := os.Remove(full); rmErr != nil {
				return fmt.Errorf("handoff: remove orphan symlink %q: %w", full, rmErr)
			}
			report.RemovedOrphanDirs = append(report.RemovedOrphanDirs, full)
			continue
		}
		if !fi.IsDir() {
			continue
		}
		// Only sweep genuinely empty orphan directories so unregistered
		// directories containing Git or uncommitted builder files are never
		// blindly destroyed.
		children, rdErr := os.ReadDir(full)
		if rdErr != nil {
			if errors.Is(rdErr, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("handoff: inspect orphan dir %q: %w", full, rdErr)
		}
		if len(children) > 0 {
			continue
		}
		if rmErr := os.Remove(full); rmErr != nil {
			if errors.Is(rmErr, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("handoff: remove empty orphan dir %q: %w", full, rmErr)
		}
		report.RemovedOrphanDirs = append(report.RemovedOrphanDirs, full)
	}
	return nil
}

func (s *Service) listRegisteredWorktrees(ctx context.Context) ([]registeredWorktree, error) {
	out, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, fmt.Errorf("handoff: list worktrees: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return parseWorktreePorcelainZ([]byte(out)), nil
}

func parseWorktreePorcelainZ(data []byte) []registeredWorktree {
	var result []registeredWorktree
	var cur *registeredWorktree

	flush := func() {
		if cur != nil && cur.Path != "" {
			result = append(result, *cur)
		}
		cur = nil
	}

	records := bytes.Split(data, []byte{0})
	for _, rec := range records {
		if len(rec) == 0 {
			flush()
			continue
		}
		s := string(rec)
		switch {
		case strings.HasPrefix(s, "worktree "):
			flush()
			p := strings.TrimPrefix(s, "worktree ")
			if p != "" {
				cur = &registeredWorktree{Path: filepath.Clean(filepath.FromSlash(p))}
			}
		case cur == nil:
			continue
		case strings.HasPrefix(s, "HEAD "):
			cur.HeadSHA = strings.TrimPrefix(s, "HEAD ")
		case strings.HasPrefix(s, "branch "):
			cur.Branch = strings.TrimPrefix(s, "branch ")
		case s == "detached":
			cur.Detached = true
		case s == "bare":
			cur.Bare = true
		case s == "locked" || strings.HasPrefix(s, "locked "):
			cur.Locked = true
		case s == "prunable" || strings.HasPrefix(s, "prunable "):
			cur.Prunable = true
		}
	}
	flush()
	return result
}

func childNameInDir(parentDir, candidate string) (string, bool) {
	cleanDir := canonicalComparePath(parentDir)
	cleanCand := canonicalComparePath(candidate)
	rel, err := filepath.Rel(cleanDir, cleanCand)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		strings.ContainsRune(rel, filepath.Separator) {
		return "", false
	}
	return rel, true
}

func canonicalComparePath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	// If the leaf does not exist yet, resolve its parent so symlinked temp dirs match.
	parent := filepath.Dir(clean)
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		return filepath.Clean(filepath.Join(resolvedParent, filepath.Base(clean)))
	}
	return clean
}

// removeCleanWorktreePath removes a registered worktree without --force so Git
// protects locked checkouts and any concurrent uncommitted edits. It returns
// (true, nil) when removed and (false, nil) when Git declined removal because
// the worktree is dirty or locked.
func (s *Service) removeCleanWorktreePath(ctx context.Context, wtPath string) (bool, error) {
	_, _, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "remove", wtPath)
	if err == nil {
		return true, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	if _, statErr := os.Lstat(wtPath); errors.Is(statErr, os.ErrNotExist) {
		return true, nil
	}
	return false, nil
}

func (s *Service) forceRemoveWorktreePath(ctx context.Context, wtPath string) error {
	_, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "remove", "--force", "--force", wtPath)
	if err == nil {
		return nil
	}
	fi, statErr := os.Lstat(wtPath)
	if errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	if statErr != nil {
		return fmt.Errorf("handoff: remove worktree %q: %w (%s)", wtPath, err, strings.TrimSpace(stderr))
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if rmErr := os.Remove(wtPath); rmErr != nil {
			return fmt.Errorf("handoff: remove worktree symlink %q: %w", wtPath, rmErr)
		}
		return nil
	}
	if rmErr := os.RemoveAll(wtPath); rmErr != nil {
		return fmt.Errorf("handoff: remove worktree %q: %w (%s)", wtPath, rmErr, strings.TrimSpace(stderr))
	}
	return nil
}
