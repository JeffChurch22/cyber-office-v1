package handoff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jbrinkman/kairon/internal/store"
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
	defaultBaseBranch string
	env               []string
	idGen             func() string
	now               func() time.Time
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
		defaultBaseBranch: defaultBase,
		env:               envCopy,
		idGen:             idGen,
		now:               nowFn,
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

	extraEnv := []string{"KAIRON_BASE_BRANCH=" + branch}
	stdout, stderr, err := s.runScript(ctx, "worktree-create.sh", extraEnv, ticketID)
	if err != nil {
		return WorktreeInfo{}, fmt.Errorf("handoff: worktree-create.sh %q failed: %w (%s)", ticketID, err, strings.TrimSpace(stderr))
	}

	wtPath := strings.TrimSpace(stdout)
	if wtPath == "" {
		wtPath = filepath.Join(s.worktreesDir, ticketID)
	}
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

// Submit validates a clean worktree, confirms it builds on base_git_sha, writes
// locked handoff.yaml, and records a handoffs row in SQLite.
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

	// Verify clean working tree before touching .office/handoff/.
	statusOut, statusErr, err := s.runGit(ctx, wtPath, nil, "status", "--porcelain")
	if err != nil {
		return SubmitResult{}, fmt.Errorf("handoff: git status in %q: %v (%s)", wtPath, err, strings.TrimSpace(statusErr))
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
		return SubmitResult{}, fmt.Errorf("handoff: resolve HEAD in %q: %v (%s)", wtPath, err, strings.TrimSpace(headErr))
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

	// Verify foreign-key targets exist and handoffID is unused before touching .office/handoff/.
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

	// Check existing handoffs for lock enforcement and qa_failed resubmission.
	existing, err := s.store.ListHandoffsByTicket(ctx, req.TicketID)
	if err != nil {
		return SubmitResult{}, fmt.Errorf("handoff: list existing handoffs: %w", err)
	}
	var failedToSupersede []store.Handoff
	for _, h := range existing {
		switch h.Status {
		case "superseded":
			continue
		case "qa_failed":
			failedToSupersede = append(failedToSupersede, h)
		default:
			return SubmitResult{}, fmt.Errorf("%w: ticket %q already has handoff %q in status %q", ErrHandoffLocked, req.TicketID, h.ID, h.Status)
		}
	}

	if rootInfo, statErr := os.Lstat(s.handoffDir); statErr == nil {
		if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
			return SubmitResult{}, fmt.Errorf("%w: handoff root %q is not a real directory", ErrInvalidInput, s.handoffDir)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return SubmitResult{}, fmt.Errorf("handoff: inspect handoff root %q: %w", s.handoffDir, statErr)
	}

	ticketTrayDir := filepath.Join(s.handoffDir, req.TicketID)
	manifestPath := filepath.Join(ticketTrayDir, "handoff.yaml")

	if trayInfo, statErr := os.Lstat(ticketTrayDir); statErr == nil {
		if trayInfo.Mode()&os.ModeSymlink != 0 || !trayInfo.IsDir() {
			return SubmitResult{}, fmt.Errorf("%w: tray path %q is not a real directory", ErrInvalidInput, ticketTrayDir)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return SubmitResult{}, fmt.Errorf("handoff: inspect tray dir %q: %w", ticketTrayDir, statErr)
	}

	var prevBytes []byte
	var prevArchivePath string
	if fi, statErr := os.Lstat(manifestPath); statErr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return SubmitResult{}, fmt.Errorf("%w: existing manifest %q is a symlink", ErrInvalidInput, manifestPath)
		}
		if len(failedToSupersede) == 0 {
			return SubmitResult{}, fmt.Errorf("%w: %q already exists on disk", ErrHandoffLocked, manifestPath)
		}
		prevBytes, err = os.ReadFile(manifestPath)
		if err != nil {
			return SubmitResult{}, fmt.Errorf("handoff: read prior manifest %q: %w", manifestPath, err)
		}
		lastFailed := failedToSupersede[len(failedToSupersede)-1]
		prevArchivePath = filepath.Join(ticketTrayDir, "handoff-"+lastFailed.ID+".yaml")
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return SubmitResult{}, fmt.Errorf("handoff: inspect manifest %q: %w", manifestPath, statErr)
	}

	// Archive prior failed manifest before writing the replacement so history is preserved.
	if prevArchivePath != "" && len(prevBytes) > 0 {
		if _, statErr := os.Lstat(prevArchivePath); errors.Is(statErr, os.ErrNotExist) {
			if err := writeManifestAtomic(prevArchivePath, prevBytes); err != nil {
				return SubmitResult{}, fmt.Errorf("handoff: archive prior manifest: %w", err)
			}
		}
	}

	if err := writeManifestAtomic(manifestPath, manifestBytes); err != nil {
		return SubmitResult{}, err
	}

	rollbackDisk := func() {
		if len(prevBytes) > 0 {
			_ = writeManifestAtomic(manifestPath, prevBytes)
		} else {
			_ = os.Remove(manifestPath)
		}
	}

	var supersededIDs []string
	rollbackAll := func() {
		rollbackDisk()
		for _, id := range supersededIDs {
			_, _ = s.store.UpdateHandoffStatus(ctx, id, "qa_failed", actor)
		}
	}

	for _, prev := range failedToSupersede {
		if _, err := s.store.UpdateHandoffStatus(ctx, prev.ID, "superseded", actor); err != nil {
			rollbackAll()
			return SubmitResult{}, fmt.Errorf("handoff: supersede failed handoff %q: %w", prev.ID, err)
		}
		supersededIDs = append(supersededIDs, prev.ID)
	}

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
	ev, err := s.store.CreateHandoff(ctx, row, actor)
	if err != nil {
		rollbackAll()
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

// PrepareQAWorktree checks out the exact head_sha of handoffID in a fresh
// detached Git worktree.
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

	if h.Status != "superseded" && strings.TrimSpace(h.HandoffPath) != "" {
		manifestAbs := s.resolveStoredManifestPath(h.HandoffPath)
		if onDisk, readErr := ReadManifest(manifestAbs); readErr == nil {
			if (onDisk.HandoffID == "" || onDisk.HandoffID == h.ID) && onDisk.HeadSHA != headSHA {
				return QAWorktree{}, fmt.Errorf("%w: manifest head_sha %s does not match store %s", ErrHeadMismatch, onDisk.HeadSHA, headSHA)
			}
		}
	}

	if err := os.MkdirAll(s.worktreesDir, 0o755); err != nil {
		return QAWorktree{}, fmt.Errorf("handoff: create worktrees dir: %w", err)
	}

	qaName, qaPath, err := s.allocateFreshQAWorktreePath(handoffID)
	if err != nil {
		return QAWorktree{}, err
	}

	_, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "add", "--detach", qaPath, headSHA)
	if err != nil {
		return QAWorktree{}, fmt.Errorf("handoff: create detached QA worktree at %s: %w (%s)", headSHA, err, strings.TrimSpace(stderr))
	}

	checkedOut, revErr, err := s.runGit(ctx, qaPath, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil || strings.TrimSpace(checkedOut) != headSHA {
		_, _, _ = s.runGit(ctx, s.repoRoot, nil, "worktree", "remove", "--force", qaPath)
		return QAWorktree{}, fmt.Errorf("%w: QA worktree HEAD %q != expected %q (%s)", ErrHeadMismatch, strings.TrimSpace(checkedOut), headSHA, strings.TrimSpace(revErr))
	}
	if _, _, symErr := s.runGit(ctx, qaPath, nil, "symbolic-ref", "--quiet", "HEAD"); symErr == nil {
		_, _, _ = s.runGit(ctx, s.repoRoot, nil, "worktree", "remove", "--force", qaPath)
		return QAWorktree{}, fmt.Errorf("handoff: QA worktree %q is not detached", qaPath)
	}

	return QAWorktree{
		HandoffID: h.ID,
		TicketID:  h.TicketID,
		HeadSHA:   headSHA,
		Path:      qaPath,
		Name:      qaName,
	}, nil
}

func (s *Service) allocateFreshQAWorktreePath(handoffID string) (string, string, error) {
	baseName := "qa-" + handoffID
	candidate := filepath.Join(s.worktreesDir, baseName)
	if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
		return baseName, candidate, nil
	}
	for range 8 {
		name := defaultIDGenerator(baseName)
		path := filepath.Join(s.worktreesDir, name)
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
	rel, err := filepath.Rel(s.worktreesDir, absTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		strings.ContainsRune(rel, filepath.Separator) || !strings.HasPrefix(rel, "qa-") {
		return fmt.Errorf("%w: %q is not a QA worktree inside %q", ErrInvalidInput, qaWorktreePath, s.worktreesDir)
	}

	_, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "remove", "--force", "--force", absTarget)
	if err != nil {
		// If git no longer tracks the path, clean up the orphan dir safely.
		if fi, statErr := os.Lstat(absTarget); statErr == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				if rmErr := os.Remove(absTarget); rmErr != nil {
					return fmt.Errorf("handoff: remove qa worktree symlink %q: %w", absTarget, rmErr)
				}
			} else if rmErr := os.RemoveAll(absTarget); rmErr != nil {
				return fmt.Errorf("handoff: remove qa worktree %q: %w (%s)", absTarget, rmErr, strings.TrimSpace(stderr))
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("handoff: remove qa worktree %q: %w (%s)", absTarget, err, strings.TrimSpace(stderr))
		}
	}
	_, _, _ = s.runGit(ctx, s.repoRoot, nil, "worktree", "prune")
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

// MergeIfApproved merges the ticket branch into base_branch via worktree-merge.sh
// only when SQLite shows a QA PASS or CEO override for that exact head_sha.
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

	tkt, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return MergeResult{}, fmt.Errorf("handoff: load ticket %q: %w", ticketID, err)
	}
	baseBranch := strings.TrimSpace(opt.baseBranch)
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(tkt.BaseBranch)
	}
	if baseBranch == "" {
		baseBranch = s.defaultBaseBranch
	}
	if err := validateBranchName(baseBranch); err != nil {
		return MergeResult{}, err
	}

	handoffs, err := s.store.ListHandoffsByTicket(ctx, ticketID)
	if err != nil {
		return MergeResult{}, fmt.Errorf("handoff: list handoffs for %q: %w", ticketID, err)
	}
	var active *store.Handoff
	for i := len(handoffs) - 1; i >= 0; i-- {
		if handoffs[i].Status != "superseded" {
			h := handoffs[i]
			active = &h
			break
		}
	}
	if active == nil {
		return MergeResult{}, fmt.Errorf("%w: ticket %q", ErrNoActiveHandoff, ticketID)
	}
	if active.Status == "merged" {
		return MergeResult{}, fmt.Errorf("%w: ticket %q handoff %q is already merged", ErrHandoffLocked, ticketID, active.ID)
	}

	// Verify the ticket branch exists and its exact tip matches the active handoff head_sha.
	branchName := ticketBranchName(ticketID)
	branchOut, branchErr, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+branchName+"^{commit}")
	if err != nil {
		return MergeResult{}, fmt.Errorf("%w: branch %q not found (%s)", ErrWorktreeNotFound, branchName, strings.TrimSpace(branchErr))
	}
	branchHead := strings.TrimSpace(branchOut)
	if branchHead != active.HeadSHA {
		return MergeResult{}, fmt.Errorf("%w: %w: branch %q is at %s, handoff %q is at %s", ErrMergeNotApproved, ErrHeadMismatch, branchName, branchHead, active.ID, active.HeadSHA)
	}

	// Verify on-disk handoff.yaml integrity if recorded.
	if strings.TrimSpace(active.HandoffPath) != "" {
		manifestAbs := s.resolveStoredManifestPath(active.HandoffPath)
		onDisk, readErr := ReadManifest(manifestAbs)
		if readErr != nil {
			return MergeResult{}, fmt.Errorf("%w: verify on-disk manifest %q: %v", ErrMergeNotApproved, manifestAbs, readErr)
		}
		if onDisk.TicketID != ticketID || onDisk.HeadSHA != active.HeadSHA {
			return MergeResult{}, fmt.Errorf("%w: %w: on-disk manifest (%s @ %s) mismatches store (%s @ %s)", ErrMergeNotApproved, ErrHeadMismatch, onDisk.TicketID, onDisk.HeadSHA, ticketID, active.HeadSHA)
		}
	}

	// Evaluate QA verdicts and CEO overrides strictly for active.HeadSHA.
	verdicts, err := s.store.ListQAVerdictsByTicket(ctx, ticketID)
	if err != nil {
		return MergeResult{}, fmt.Errorf("handoff: list qa verdicts for %q: %w", ticketID, err)
	}
	overrides, err := s.store.ListCEOOverridesByTicket(ctx, ticketID)
	if err != nil {
		return MergeResult{}, fmt.Errorf("handoff: list ceo overrides for %q: %w", ticketID, err)
	}

	var (
		latestExactVerdict *store.QAVerdict
		hasStalePass       bool
		exactOverride      *store.CEOOverride
		hasStaleOverride   bool
	)
	for i := range verdicts {
		v := verdicts[i]
		if v.HeadSHA == active.HeadSHA && v.HandoffID == active.ID {
			cp := v
			latestExactVerdict = &cp
		} else if v.Verdict == "PASS" {
			hasStalePass = true
		}
	}
	for i := range overrides {
		o := overrides[i]
		if o.Actor != "ceo" || strings.TrimSpace(o.Reason) == "" {
			continue
		}
		if o.HeadSHA == active.HeadSHA && (o.HandoffID == "" || o.HandoffID == active.ID) {
			cp := o
			exactOverride = &cp
		} else {
			hasStaleOverride = true
		}
	}

	var (
		approvalSource string
		verdictID      string
		overrideID     string
		overrideReason string
	)
	switch {
	case active.Status != "qa_failed" && latestExactVerdict != nil && latestExactVerdict.Verdict == "PASS":
		approvalSource = "qa_pass"
		verdictID = latestExactVerdict.ID
	case exactOverride != nil:
		approvalSource = "ceo_override"
		overrideID = exactOverride.ID
		overrideReason = exactOverride.Reason
	case active.Status == "qa_failed" || (latestExactVerdict != nil && latestExactVerdict.Verdict == "FAIL"):
		return MergeResult{}, fmt.Errorf("%w: %w: ticket %q at %s", ErrMergeNotApproved, ErrQAVetoed, ticketID, active.HeadSHA)
	case hasStalePass || hasStaleOverride:
		return MergeResult{}, fmt.Errorf("%w: %w: ticket %q has approval only for an older head_sha, not %s", ErrMergeNotApproved, ErrStaleApproval, ticketID, active.HeadSHA)
	default:
		return MergeResult{}, fmt.Errorf("%w: ticket %q at %s has no QA PASS verdict or CEO override", ErrMergeNotApproved, ticketID, active.HeadSHA)
	}

	// Ensure repoRoot working tree is clean (ignoring untracked .office/ and .worktrees/ runtime dirs)
	// and checked out on baseBranch before calling worktree-merge.sh.
	if err := s.checkRepoRootClean(ctx); err != nil {
		return MergeResult{}, err
	}

	curBranchOut, _, curBranchErr := s.runGit(ctx, s.repoRoot, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	if curBranchErr != nil || strings.TrimSpace(curBranchOut) != baseBranch {
		if _, coErr, err := s.runGit(ctx, s.repoRoot, nil, "checkout", "--quiet", baseBranch); err != nil {
			return MergeResult{}, fmt.Errorf("handoff: checkout base branch %q: %w (%s)", baseBranch, err, strings.TrimSpace(coErr))
		}
	}

	mergeOut, mergeErr, err := s.runScript(ctx, "worktree-merge.sh", nil, ticketID)
	if err != nil {
		detail := strings.TrimSpace(mergeErr)
		if detail == "" {
			detail = strings.TrimSpace(mergeOut)
		}
		return MergeResult{}, fmt.Errorf("%w: worktree-merge.sh %q failed: %v (%s)", ErrMergeConflict, ticketID, err, detail)
	}

	mergeHeadOut, mergeHeadErr, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return MergeResult{}, fmt.Errorf("handoff: resolve merge commit SHA: %w (%s)", err, strings.TrimSpace(mergeHeadErr))
	}
	mergeCommitSHA := strings.TrimSpace(mergeHeadOut)
	mergedOK, err := s.isAncestor(ctx, s.repoRoot, active.HeadSHA, mergeCommitSHA)
	if err != nil {
		return MergeResult{}, err
	}
	if !mergedOK {
		return MergeResult{}, fmt.Errorf("%w: commit %s was not merged into %s (%s)", ErrMergeConflict, active.HeadSHA, baseBranch, mergeCommitSHA)
	}

	actor := strings.TrimSpace(opt.actor)
	if actor == "" {
		if approvalSource == "ceo_override" {
			actor = "ceo"
		} else {
			actor = "merge-service"
		}
	}

	if _, err := s.store.UpdateHandoffStatus(ctx, active.ID, "merged", actor); err != nil {
		return MergeResult{}, fmt.Errorf("handoff: mark handoff %q merged: %w", active.ID, err)
	}
	ev, err := s.store.AppendEvent(ctx, "merge.completed", "ticket", ticketID, actor, map[string]string{
		"ticket_id":        ticketID,
		"handoff_id":       active.ID,
		"base_branch":      baseBranch,
		"head_sha":         active.HeadSHA,
		"merge_commit_sha": mergeCommitSHA,
		"approval_source":  approvalSource,
		"verdict_id":       verdictID,
		"override_id":      overrideID,
		"override_reason":  overrideReason,
	})
	if err != nil {
		return MergeResult{}, fmt.Errorf("handoff: log merge.completed event: %w", err)
	}

	return MergeResult{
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
	}, nil
}

func (s *Service) checkRepoRootClean(ctx context.Context) error {
	out, stderr, err := s.runGit(ctx, s.repoRoot, nil, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("handoff: git status in repo root: %w (%s)", err, strings.TrimSpace(stderr))
	}
	var dirty []string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "?? ") {
			path := strings.TrimSpace(strings.TrimPrefix(line, "?? "))
			if path == ".office/" || path == ".worktrees/" ||
				strings.HasPrefix(path, ".office/") || strings.HasPrefix(path, ".worktrees/") {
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

// CleanupWorktrees safely removes leftover QA, merged, orphan, and prunable
// worktrees left by crashed processes without deleting handoff.yaml history.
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

	keptRegistered := make(map[string]bool)
	for _, wtPath := range registered {
		name, inside := s.childNameInWorktreesDir(wtPath)
		if !inside {
			continue
		}

		shouldRemove := strings.HasPrefix(name, "qa-")
		if !shouldRemove {
			handoffs, listErr := s.store.ListHandoffsByTicket(ctx, name)
			if listErr == nil {
				for i := len(handoffs) - 1; i >= 0; i-- {
					if handoffs[i].Status == "superseded" {
						continue
					}
					if handoffs[i].Status == "merged" {
						shouldRemove = true
					}
					break
				}
			}
		}

		if !shouldRemove {
			keptRegistered[name] = true
			continue
		}

		if err := s.forceRemoveWorktreePath(ctx, wtPath); err != nil {
			return report, err
		}
		report.RemovedWorktrees = append(report.RemovedWorktrees, wtPath)
	}

	entries, err := os.ReadDir(s.worktreesDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return report, fmt.Errorf("handoff: read worktrees dir %q: %w", s.worktreesDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if keptRegistered[name] {
			continue
		}
		full := filepath.Join(s.worktreesDir, name)
		fi, statErr := os.Lstat(full)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return report, fmt.Errorf("handoff: stat orphan worktree %q: %w", full, statErr)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			if rmErr := os.Remove(full); rmErr != nil {
				return report, fmt.Errorf("handoff: remove orphan symlink %q: %w", full, rmErr)
			}
		} else {
			if rmErr := os.RemoveAll(full); rmErr != nil {
				return report, fmt.Errorf("handoff: remove orphan dir %q: %w", full, rmErr)
			}
		}
		report.RemovedOrphanDirs = append(report.RemovedOrphanDirs, full)
	}

	if _, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "prune", "--expire=now"); err != nil {
		return report, fmt.Errorf("handoff: final git worktree prune: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return report, nil
}

func (s *Service) listRegisteredWorktrees(ctx context.Context) ([]string, error) {
	out, stderr, err := s.runGit(ctx, s.repoRoot, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("handoff: list worktrees: %w (%s)", err, strings.TrimSpace(stderr))
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "worktree ") {
			p := strings.TrimPrefix(line, "worktree ")
			if p != "" {
				paths = append(paths, filepath.Clean(p))
			}
		}
	}
	return paths, nil
}

func (s *Service) childNameInWorktreesDir(candidate string) (string, bool) {
	cleanDir := filepath.Clean(s.worktreesDir)
	cleanCand := filepath.Clean(candidate)
	if resolved, err := filepath.EvalSymlinks(cleanCand); err == nil {
		cleanCand = filepath.Clean(resolved)
	}
	if resolvedDir, err := filepath.EvalSymlinks(cleanDir); err == nil {
		cleanDir = filepath.Clean(resolvedDir)
	}
	rel, err := filepath.Rel(cleanDir, cleanCand)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		strings.ContainsRune(rel, filepath.Separator) {
		return "", false
	}
	return rel, true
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
