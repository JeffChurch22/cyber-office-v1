package territory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jbrinkman/kairon/internal/acp"
)

// Sentinel errors returned by PathAuthorizer.
var (
	ErrTerritoryDenied = errors.New("territory: path access denied")
	ErrHandoffLocked   = errors.New("territory: handoff tray is locked after submission")
	ErrInvalidPolicy   = errors.New("territory: invalid policy")
)

// Role identifies the seat role evaluated by three-way ownership rules.
type Role string

const (
	RoleCEO        Role = "ceo"
	RoleBoss       Role = "boss"
	RoleAuditor    Role = "auditor"
	RoleArchitect  Role = "architect"
	RoleLead       Role = "lead"
	RoleStaff      Role = "staff"
	RoleContractor Role = "contractor"
	RoleQAVerifier Role = "qa_verifier"
)

var validRoles = map[Role]bool{
	RoleCEO:        true,
	RoleBoss:       true,
	RoleAuditor:    true,
	RoleArchitect:  true,
	RoleLead:       true,
	RoleStaff:      true,
	RoleContractor: true,
	RoleQAVerifier: true,
}

var defaultToolActions = map[string]ToolAction{
	"read_file":                  ToolActionRead,
	"view_file":                  ToolActionRead,
	"list_dir":                   ToolActionRead,
	"grep_search":                ToolActionRead,
	"find_by_name":               ToolActionRead,
	"write_file":                 ToolActionWrite,
	"write_to_file":              ToolActionWrite,
	"edit_file":                  ToolActionWrite,
	"replace_file_content":       ToolActionWrite,
	"multi_replace_file_content": ToolActionWrite,
	"delete_file":                ToolActionWrite,
	"move_file":                  ToolActionWrite,
	"rename_file":                ToolActionWrite,
	"mkdir":                      ToolActionWrite,
}

// Policy configures one seat's file ownership boundaries inside WorkspaceRoot.
type Policy struct {
	WorkspaceRoot    string
	SeatID           string
	Role             Role
	Department       string
	ActiveTickets    []string
	AllowedWorktrees []string
	ReadGlobs        []string
	WriteGlobs       []string
	ForbiddenGlobs   []string
	HandoffLock      HandoffLockChecker
	GrantChecker     GrantChecker
}

// ToolAction identifies whether a pre-tool hook call reads or writes paths.
type ToolAction string

const (
	ToolActionRead  ToolAction = "read"
	ToolActionWrite ToolAction = "write"
)

// ToolCall describes a file-touching tool invocation checked by pre-tool hooks.
type ToolCall struct {
	ToolName string
	Action   ToolAction
	Paths    []string
	Cwd      string
}

// PathAuthorizer enforces three-way ownership rules across desks, worktrees,
// and the Handoff Tray. All fields are immutable after construction so
// concurrent authorization checks are race-free.
type PathAuthorizer struct {
	workspaceRoot    string
	seatID           string
	role             Role
	department       string
	activeTickets    map[string]bool
	allowedWorktrees map[string]string // worktree dir name -> ticket ID
	readGlobs        []string
	writeGlobs       []string
	forbiddenGlobs   []string
	handoffLock      HandoffLockChecker
	grantChecker     GrantChecker
}

// NewPathAuthorizer validates policy and constructs an immutable PathAuthorizer.
func NewPathAuthorizer(policy Policy) (*PathAuthorizer, error) {
	if strings.TrimSpace(policy.WorkspaceRoot) == "" {
		return nil, fmt.Errorf("%w: workspace root is required", ErrInvalidPolicy)
	}
	wsRoot, err := ResolveRealPath(policy.WorkspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid workspace root %q: %v", ErrInvalidPolicy, policy.WorkspaceRoot, err)
	}
	info, err := os.Stat(wsRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: workspace root %q: %v", ErrInvalidPolicy, policy.WorkspaceRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: workspace root %q is not a directory", ErrInvalidPolicy, policy.WorkspaceRoot)
	}

	if err := validateSegment("seat_id", policy.SeatID); err != nil {
		return nil, err
	}
	if !validRoles[policy.Role] {
		return nil, fmt.Errorf("%w: unknown role %q", ErrInvalidPolicy, policy.Role)
	}

	activeTickets := make(map[string]bool, len(policy.ActiveTickets))
	for _, ticket := range policy.ActiveTickets {
		if err := validateSegment("active_ticket", ticket); err != nil {
			return nil, err
		}
		activeTickets[ticket] = true
	}

	allowedWorktrees := make(map[string]string)
	if len(policy.AllowedWorktrees) > 0 {
		for _, wt := range policy.AllowedWorktrees {
			if err := validateSegment("allowed_worktree", wt); err != nil {
				return nil, err
			}
			ticketID := wt
			if policy.Role == RoleContractor {
				if !activeTickets[wt] {
					ticketID = strings.TrimPrefix(wt, "contractor-")
				}
				if !activeTickets[ticketID] {
					return nil, fmt.Errorf("%w: contractor allowed_worktree %q has no matching active ticket %q", ErrInvalidPolicy, wt, ticketID)
				}
			}
			allowedWorktrees[wt] = ticketID
		}
	} else {
		for ticket := range activeTickets {
			if policy.Role == RoleContractor {
				allowedWorktrees["contractor-"+ticket] = ticket
			} else {
				allowedWorktrees[ticket] = ticket
			}
		}
	}

	readGlobs, err := copyValidatedGlobs(policy.ReadGlobs)
	if err != nil {
		return nil, err
	}
	writeGlobs, err := copyValidatedGlobs(policy.WriteGlobs)
	if err != nil {
		return nil, err
	}
	forbiddenGlobs, err := copyValidatedGlobs(policy.ForbiddenGlobs)
	if err != nil {
		return nil, err
	}

	return &PathAuthorizer{
		workspaceRoot:    wsRoot,
		seatID:           policy.SeatID,
		role:             policy.Role,
		department:       policy.Department,
		activeTickets:    activeTickets,
		allowedWorktrees: allowedWorktrees,
		readGlobs:        readGlobs,
		writeGlobs:       writeGlobs,
		forbiddenGlobs:   forbiddenGlobs,
		handoffLock:      policy.HandoffLock,
		grantChecker:     policy.GrantChecker,
	}, nil
}

// AuthorizePath enforces the three-way ownership rules for one file operation.
func (a *PathAuthorizer) AuthorizePath(ctx context.Context, op acp.FileOp, path string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if a == nil {
		return deny("no territory authorizer configured")
	}
	if op != acp.FileOpRead && op != acp.FileOpWrite {
		return deny("unsupported file operation %q", op)
	}

	resolved, err := ResolveRealPath(path)
	if err != nil {
		return err
	}

	rel, ok := isWithinRoot(a.workspaceRoot, resolved)
	if !ok || rel == "" {
		return deny("%q is outside workspace root", path)
	}

	parts := strings.Split(rel, "/")
	switch {
	case len(parts) >= 2 && parts[0] == ".office" && parts[1] == "desks":
		return a.authorizeDesk(op, parts, path)
	case parts[0] == ".worktrees":
		return a.authorizeWorktree(ctx, op, parts, path)
	case len(parts) >= 2 && parts[0] == ".office" && parts[1] == "handoff":
		return a.authorizeHandoff(ctx, op, parts, path)
	default:
		return deny("%q is outside allowed territory zones", path)
	}
}

func (a *PathAuthorizer) authorizeDesk(op acp.FileOp, parts []string, rawPath string) error {
	if len(parts) < 4 || parts[2] == "" {
		return deny("%q must target a file inside a seat desk folder", rawPath)
	}
	deskSeat := parts[2]
	if deskSeat == a.seatID {
		if a.role == RoleContractor {
			return deny("contractors do not own permanent desks: %q", rawPath)
		}
		return nil
	}

	switch a.role {
	case RoleBoss, RoleCEO, RoleAuditor:
		if op == acp.FileOpRead {
			return nil
		}
		return deny("role %s has read-only access to desk %q", a.role, deskSeat)
	default:
		return deny("seat %q cannot access peer desk %q", a.seatID, deskSeat)
	}
}

func (a *PathAuthorizer) authorizeWorktree(ctx context.Context, op acp.FileOp, parts []string, rawPath string) error {
	if len(parts) < 3 || parts[1] == "" {
		return deny("%q must target a file inside a ticket worktree", rawPath)
	}
	wtName := parts[1]
	ticketID, allowed := a.allowedWorktrees[wtName]
	if !allowed {
		return deny("worktree %q is not assigned to seat %q", wtName, a.seatID)
	}

	subRel := strings.Join(parts[2:], "/")
	if err := a.checkContractorGrant(ctx, ticketID, subRel); err != nil {
		return err
	}
	if matchAnyForbiddenGlob(a.forbiddenGlobs, subRel) {
		return deny("%q matches a forbidden path pattern", rawPath)
	}

	if op == acp.FileOpWrite {
		if a.role == RoleQAVerifier || a.role == RoleAuditor {
			return deny("role %s cannot write inside worktrees", a.role)
		}
		if !matchAnyGlob(a.writeGlobs, subRel) {
			return deny("%q is outside allowed write patterns", rawPath)
		}
		return nil
	}

	if !matchAnyGlob(a.readGlobs, subRel) {
		return deny("%q is outside allowed read patterns", rawPath)
	}
	return nil
}

func (a *PathAuthorizer) authorizeHandoff(ctx context.Context, op acp.FileOp, parts []string, rawPath string) error {
	if len(parts) < 4 || parts[2] == "" {
		return deny("%q must target a file inside a ticket handoff folder", rawPath)
	}
	ticket := parts[2]

	if op == acp.FileOpRead {
		switch a.role {
		case RoleBoss, RoleCEO, RoleAuditor:
			return nil
		case RoleQAVerifier:
			if len(a.activeTickets) == 0 || a.activeTickets[ticket] {
				return nil
			}
			return deny("qa verifier is not assigned to ticket %q", ticket)
		case RoleLead, RoleStaff, RoleContractor, RoleArchitect:
			if !a.activeTickets[ticket] {
				return deny("ticket %q is not assigned to seat %q", ticket, a.seatID)
			}
			if err := a.checkContractorGrant(ctx, ticket, ""); err != nil {
				return err
			}
			return nil
		default:
			return deny("role %s cannot read handoff tray", a.role)
		}
	}

	// Write path: reject locked handoffs first (disk lock and store lock).
	manifestPath := filepath.Join(a.workspaceRoot, ".office", "handoff", ticket, "handoff.yaml")
	if _, err := os.Lstat(manifestPath); err == nil {
		return denyLocked("handoff tray for ticket %q already contains handoff.yaml", ticket)
	} else if !errors.Is(err, os.ErrNotExist) {
		return deny("checking handoff lock for ticket %q: %v", ticket, err)
	}

	if a.handoffLock != nil {
		locked, err := a.handoffLock.IsHandoffLocked(ctx, ticket)
		if err != nil {
			return deny("checking handoff store lock for ticket %q: %v", ticket, err)
		}
		if locked {
			return denyLocked("handoff tray for ticket %q is locked in store", ticket)
		}
	}

	// Only an assigned Lead or Contractor may create/submit into the Handoff Tray.
	if (a.role != RoleLead && a.role != RoleContractor) || !a.activeTickets[ticket] {
		return deny("role %s cannot write to handoff tray for ticket %q", a.role, ticket)
	}
	if err := a.checkContractorGrant(ctx, ticket, ""); err != nil {
		return err
	}
	return nil
}

func (a *PathAuthorizer) checkContractorGrant(ctx context.Context, ticketID, subRel string) error {
	if a.role != RoleContractor {
		return nil
	}
	if a.grantChecker == nil {
		return deny("contractor grant checker is required for ticket %q", ticketID)
	}
	if subRel != "" {
		if scoped, ok := a.grantChecker.(ScopedGrantChecker); ok {
			if err := scoped.CheckGrantPath(ctx, a.seatID, ticketID, subRel); err != nil {
				return denyWithCause(err, "contractor grant denied for ticket %q", ticketID)
			}
			return nil
		}
	}
	if err := a.grantChecker.CheckGrant(ctx, a.seatID, ticketID); err != nil {
		return denyWithCause(err, "contractor grant denied for ticket %q", ticketID)
	}
	return nil
}

// OpenRootFor opens an os.Root anchored at resolved's deepest existing
// territory zone folder (or WorkspaceRoot when the zone folder does not exist
// yet, such as a first write into a new ticket's handoff tray). It canonicalizes
// resolved first, rejects symlinks inside WorkspaceRoot, and descends from
// WorkspaceRoot one segment at a time via os.Root.Lstat + os.Root.OpenRoot so
// ancestor symlink swaps cannot escape WorkspaceRoot. Implements
// acp.RootConfiningAuthorizer.
func (a *PathAuthorizer) OpenRootFor(resolved string) (*os.Root, string, error) {
	if a == nil {
		return nil, "", deny("no territory authorizer configured")
	}
	canon, err := resolveRealPath(resolved, a.workspaceRoot)
	if err != nil {
		return nil, "", err
	}
	rel, ok := isWithinRoot(a.workspaceRoot, canon)
	if !ok || rel == "" {
		return nil, "", deny("%q is outside workspace root", resolved)
	}

	parts := strings.Split(rel, "/")
	var zoneParts []string
	switch {
	case len(parts) >= 4 && parts[0] == ".office" && parts[1] == "desks":
		zoneParts = parts[:3]
	case len(parts) >= 3 && parts[0] == ".worktrees":
		zoneParts = parts[:2]
	case len(parts) >= 4 && parts[0] == ".office" && parts[1] == "handoff":
		zoneParts = parts[:3]
	default:
		return nil, "", deny("%q is outside allowed territory zones", resolved)
	}

	wsInfo, err := os.Lstat(a.workspaceRoot)
	if err != nil {
		return nil, "", deny("inspecting workspace root %q: %v", a.workspaceRoot, err)
	}
	if wsInfo.Mode()&os.ModeSymlink != 0 || wsInfo.Mode()&os.ModeIrregular != 0 || !wsInfo.IsDir() {
		return nil, "", deny("workspace root %q is not a real directory", a.workspaceRoot)
	}

	curRoot, err := os.OpenRoot(a.workspaceRoot)
	if err != nil {
		return nil, "", fmt.Errorf("opening workspace root: %w", err)
	}

	for depth, seg := range zoneParts {
		info, statErr := curRoot.Lstat(seg)
		if errors.Is(statErr, os.ErrNotExist) {
			subRel := filepath.FromSlash(strings.Join(parts[depth:], "/"))
			return curRoot, subRel, nil
		}
		if statErr != nil {
			_ = curRoot.Close()
			return nil, "", deny("inspecting territory root segment %q: %v", seg, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
			_ = curRoot.Close()
			return nil, "", deny("territory root segment %q is not a real directory", seg)
		}
		nextRoot, openErr := curRoot.OpenRoot(seg)
		_ = curRoot.Close()
		if openErr != nil {
			return nil, "", deny("opening territory root segment %q: %v", seg, openErr)
		}
		curRoot = nextRoot
	}

	subRel := filepath.FromSlash(strings.Join(parts[len(zoneParts):], "/"))
	return curRoot, subRel, nil
}

// AuthorizeToolCall verifies every path touched by a pre-tool hook invocation.
func (a *PathAuthorizer) AuthorizeToolCall(ctx context.Context, call ToolCall) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if a == nil {
		return deny("no territory authorizer configured")
	}
	if len(call.Paths) == 0 {
		return deny("tool call %q specifies no paths", call.ToolName)
	}

	action := call.Action
	if action == "" {
		action = defaultToolActions[strings.ToLower(strings.TrimSpace(call.ToolName))]
	}
	var op acp.FileOp
	switch action {
	case ToolActionRead:
		op = acp.FileOpRead
	case ToolActionWrite:
		op = acp.FileOpWrite
	default:
		return deny("unknown tool action for tool %q", call.ToolName)
	}

	for _, rawPath := range call.Paths {
		if rawPath == "" {
			return deny("tool call %q contains an empty path", call.ToolName)
		}
		target := rawPath
		if !filepath.IsAbs(target) {
			if hasRootOrVolumePrefix(rawPath) {
				return deny("path %q is rooted or drive-relative and cannot be joined onto cwd", rawPath)
			}
			if call.Cwd == "" || !filepath.IsAbs(call.Cwd) {
				return deny("relative path %q requires an absolute cwd", rawPath)
			}
			// Concatenate raw so filepath.Join does not collapse symlink/.. before ResolveRealPath.
			target = call.Cwd + string(filepath.Separator) + rawPath
		}
		if err := a.AuthorizePath(ctx, op, target); err != nil {
			return err
		}
	}
	return nil
}

// LockWrite implements acp.WriteLockingAuthorizer by acquiring the per-ticket
// contractor lock around writes inside a contractor worktree so concurrent
// RevokeOnClose cannot archive and delete the worktree before the write commits.
func (a *PathAuthorizer) LockWrite(ctx context.Context, resolved string) (func(), error) {
	noop := func() {}
	if a == nil || a.role != RoleContractor {
		return noop, nil
	}
	rel, ok := isWithinRoot(a.workspaceRoot, resolved)
	if !ok || rel == "" {
		return noop, nil
	}
	parts := strings.Split(rel, "/")
	if len(parts) < 3 || parts[0] != ".worktrees" || parts[1] == "" {
		return noop, nil
	}
	ticketID, allowed := a.allowedWorktrees[parts[1]]
	if !allowed || validateSegment("ticket_id", ticketID) != nil {
		return noop, nil
	}
	unlock, err := lockTicketOperation(ctx, a.workspaceRoot, ticketID)
	if err != nil {
		return nil, err
	}
	return unlock, nil
}

var _ acp.WriteLockingAuthorizer = (*PathAuthorizer)(nil)

func hasRootOrVolumePrefix(p string) bool {
	if p == "" {
		return false
	}
	if p[0] == '/' || p[0] == '\\' {
		return true
	}
	if filepath.VolumeName(p) != "" {
		return true
	}
	return hasWindowsDrivePrefix(p)
}

func validateSegment(field, value string) error {
	if value == "" || strings.TrimSpace(value) != value {
		return fmt.Errorf("%w: %s %q cannot be empty or have surrounding whitespace", ErrInvalidPolicy, field, value)
	}
	if value == "." || value == ".." || strings.ContainsAny(value, "/\\\x00") {
		return fmt.Errorf("%w: %s %q must be a single path segment", ErrInvalidPolicy, field, value)
	}
	return nil
}

func copyValidatedGlobs(patterns []string) ([]string, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	out := make([]string, len(patterns))
	for i, pat := range patterns {
		if err := ValidateGlob(pat); err != nil {
			return nil, err
		}
		out[i] = pat
	}
	return out, nil
}

func matchAnyGlob(patterns []string, target string) bool {
	for _, pat := range patterns {
		if MatchGlob(pat, target) {
			return true
		}
	}
	return false
}

func matchAnyForbiddenGlob(patterns []string, target string) bool {
	return matchAnyGlobForOS(patterns, target, runtime.GOOS == "windows" || runtime.GOOS == "darwin")
}

func matchAnyGlobForOS(patterns []string, target string, caseInsensitive bool) bool {
	for _, pat := range patterns {
		if matchGlobCase(pat, target, caseInsensitive) {
			return true
		}
	}
	return false
}

func deny(format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	return fmt.Errorf("%w: %w: %s", acp.ErrPathDenied, ErrTerritoryDenied, msg)
}

func denyWithCause(cause error, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	return fmt.Errorf("%w: %w: %s: %w", acp.ErrPathDenied, ErrTerritoryDenied, msg, cause)
}

func denyLocked(format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	return fmt.Errorf("%w: %w: %w: %s", acp.ErrPathDenied, ErrTerritoryDenied, ErrHandoffLocked, msg)
}
