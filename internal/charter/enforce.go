package charter

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/jbrinkman/kairon/internal/acp"
	"github.com/jbrinkman/kairon/internal/territory"
)

type parsedDenyRule struct {
	raw    string
	action string
	target string
}

// Enforcer enforces a compiled role charter in Go code:
//   - File read/write paths via internal/territory.PathAuthorizer (including
//     every forbidden_glob from both territory and forbidden rules)
//   - Denied permission rules from forbidden[].deny_permissions
//   - Tool allowlist and forbidden tools
//   - Governance action denials (e.g. pr.merge, ticket.close, qa.override)
//   - Subagent delegation depth and allowed down-tier model slugs
//
// All fields are immutable after construction so concurrent calls are race-free.
type Enforcer struct {
	role              string
	workspaceRoot     string
	pathAuth          *territory.PathAuthorizer
	allowedTools      map[string]bool
	forbiddenTools    map[string]bool
	deniedActions     map[string]bool
	deniedPermissions []parsedDenyRule
	subagents         SubagentSpec
	downTierModels    map[string]bool
}

// NewEnforcer builds an immutable runtime Enforcer from a CompiledCharter.
// compiled.TerritoryPolicy must carry a valid WorkspaceRoot.
func NewEnforcer(compiled *CompiledCharter) (*Enforcer, error) {
	if compiled == nil {
		return nil, fmt.Errorf("%w: nil compiled charter", ErrInvalidCharter)
	}
	pa, err := territory.NewPathAuthorizer(compiled.TerritoryPolicy)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCharter, err)
	}

	allowedTools := make(map[string]bool, len(compiled.AllowedTools))
	for _, t := range compiled.AllowedTools {
		allowedTools[t] = true
	}
	forbiddenTools := make(map[string]bool, len(compiled.ForbiddenTools))
	for _, t := range compiled.ForbiddenTools {
		forbiddenTools[t] = true
	}
	deniedActions := make(map[string]bool, len(compiled.DeniedActions))
	for _, a := range compiled.DeniedActions {
		deniedActions[a] = true
	}
	downTier := make(map[string]bool, len(compiled.Subagents.DownTierModels))
	for _, m := range compiled.Subagents.DownTierModels {
		downTier[m] = true
	}
	var deniedPerms []parsedDenyRule
	for _, raw := range compiled.DeniedPermissions {
		trimmed := strings.TrimSpace(raw)
		if err := ValidateDenyPermissionRule(trimmed); err != nil {
			return nil, fmt.Errorf("%w: invalid denied permission rule %q: %v", ErrInvalidCharter, raw, err)
		}
		action, target, ok := splitPermissionRule(trimmed)
		if !ok {
			return nil, fmt.Errorf("%w: invalid denied permission rule %q", ErrInvalidCharter, raw)
		}
		deniedPerms = append(deniedPerms, parsedDenyRule{
			raw:    trimmed,
			action: action,
			target: target,
		})
	}
	wsRoot := compiled.TerritoryPolicy.WorkspaceRoot
	if strings.TrimSpace(wsRoot) != "" {
		resolvedRoot, resolveErr := territory.ResolveRealPath(wsRoot)
		if resolveErr != nil {
			return nil, fmt.Errorf("%w: resolve workspace root %q: %v", ErrInvalidCharter, wsRoot, resolveErr)
		}
		wsRoot = resolvedRoot
	}

	return &Enforcer{
		role:              compiled.Role,
		workspaceRoot:     wsRoot,
		pathAuth:          pa,
		allowedTools:      allowedTools,
		forbiddenTools:    forbiddenTools,
		deniedActions:     deniedActions,
		deniedPermissions: deniedPerms,
		subagents:         cloneSubagentSpec(compiled.Subagents),
		downTierModels:    downTier,
	}, nil
}

// PathAuthorizer returns the underlying three-way territory PathAuthorizer.
func (e *Enforcer) PathAuthorizer() *territory.PathAuthorizer {
	if e == nil {
		return nil
	}
	return e.pathAuth
}

// AuthorizePath enforces charter file tool capabilities, three-way territory,
// and merged forbidden_glob rules across all territory zones.
// Implements acp.PathAuthorizer.
func (e *Enforcer) AuthorizePath(ctx context.Context, op acp.FileOp, p string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if e == nil || e.pathAuth == nil {
		return fmt.Errorf("%w: %w: no charter path authorizer configured", acp.ErrPathDenied, territory.ErrTerritoryDenied)
	}
	switch op {
	case acp.FileOpRead:
		if err := e.AuthorizeTool("read_file"); err != nil {
			return fmt.Errorf("%w: %w", acp.ErrPathDenied, err)
		}
	case acp.FileOpWrite:
		if e.AuthorizeTool("write_file") != nil && e.AuthorizeTool("edit_file") != nil {
			return fmt.Errorf("%w: %w: role %q is not permitted to write files (requires write_file or edit_file)", acp.ErrPathDenied, ErrToolForbidden, e.role)
		}
	default:
		return fmt.Errorf("%w: %w: unsupported file operation %q", acp.ErrPathDenied, territory.ErrTerritoryDenied, op)
	}
	if err := e.pathAuth.AuthorizePath(ctx, op, p); err != nil {
		return err
	}
	resolved, err := territory.ResolveRealPath(p)
	if err != nil {
		return fmt.Errorf("%w: %w: resolve path %q: %v", acp.ErrPathDenied, ErrActionForbidden, p, err)
	}
	if rule, denied := e.matchDeniedPathPermission(op, resolved); denied {
		return fmt.Errorf("%w: %w: path %q denied by %s", acp.ErrPathDenied, ErrActionForbidden, p, rule)
	}
	if resolved != p {
		if rule, denied := e.matchDeniedPathPermission(op, p); denied {
			return fmt.Errorf("%w: %w: path %q denied by %s", acp.ErrPathDenied, ErrActionForbidden, p, rule)
		}
	}
	return nil
}

// OpenRootFor opens an os.Root confined to the deepest territory zone folder.
// Implements acp.RootConfiningAuthorizer.
func (e *Enforcer) OpenRootFor(resolved string) (*os.Root, string, error) {
	if e == nil || e.pathAuth == nil {
		return nil, "", fmt.Errorf("%w: %w: no charter path authorizer configured", acp.ErrPathDenied, territory.ErrTerritoryDenied)
	}
	return e.pathAuth.OpenRootFor(resolved)
}

// AuthorizeTool checks whether toolName is in the charter's exact Antigravity
// tool allowlist and not explicitly forbidden.
func (e *Enforcer) AuthorizeTool(toolName string) error {
	if e == nil {
		return fmt.Errorf("%w: no charter enforcer configured", ErrToolForbidden)
	}
	if !IsValidTool(toolName) {
		return fmt.Errorf("%w: %q is not a valid Antigravity tool", ErrToolForbidden, toolName)
	}
	if e.forbiddenTools[toolName] {
		return fmt.Errorf("%w: tool %q is explicitly forbidden for role %q", ErrToolForbidden, toolName, e.role)
	}
	if !e.allowedTools[toolName] {
		return fmt.Errorf("%w: tool %q is not in allowlist for role %q", ErrToolForbidden, toolName, e.role)
	}
	if rule, denied := e.matchDeniedToolPermission(toolName); denied {
		return fmt.Errorf("%w: tool %q is denied by permission rule %q for role %q", ErrToolForbidden, toolName, rule, e.role)
	}
	return nil
}

// AuthorizeToolCall verifies both the tool allowlist and every file path
// touched by a pre-tool hook invocation using the exact same file-capability,
// territory, and cross-zone forbidden_glob rules as AuthorizePath. It rejects
// attempts to downgrade a write-capable tool (write_file, edit_file) to a
// read-only check.
func (e *Enforcer) AuthorizeToolCall(ctx context.Context, call territory.ToolCall) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if err := e.AuthorizeTool(call.ToolName); err != nil {
		return err
	}
	if (call.ToolName == "write_file" || call.ToolName == "edit_file") && call.Action == territory.ToolActionRead {
		return fmt.Errorf("%w: write tool %q cannot be authorized as a read action", ErrToolForbidden, call.ToolName)
	}
	if e.pathAuth == nil {
		return fmt.Errorf("%w: %w: no charter path authorizer configured", acp.ErrPathDenied, territory.ErrTerritoryDenied)
	}
	op, targets, err := territory.ParseToolCall(call)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := e.AuthorizePath(ctx, op, target); err != nil {
			return err
		}
	}
	return nil
}

// AuthorizeAction enforces governance action denials declared in forbidden[].deny_actions.
// Unknown action IDs fail closed with ErrActionForbidden.
func (e *Enforcer) AuthorizeAction(action string) error {
	if e == nil {
		return fmt.Errorf("%w: no charter enforcer configured", ErrActionForbidden)
	}
	if !actionIDRe.MatchString(action) {
		return fmt.Errorf("%w: invalid action identifier %q", ErrActionForbidden, action)
	}
	if !IsValidAction(action) {
		return fmt.Errorf("%w: unknown governance action %q", ErrActionForbidden, action)
	}
	if e.deniedActions[action] {
		return fmt.Errorf("%w: action %q is denied for role %q", ErrActionForbidden, action, e.role)
	}
	return nil
}

// AuthorizePermission checks a runtime action(target) permission request (such
// as "command(git merge)" or "read_url(https://example.com)") against
// forbidden[].deny_permissions.
func (e *Enforcer) AuthorizePermission(rule string) error {
	if e == nil {
		return fmt.Errorf("%w: no charter enforcer configured", ErrActionForbidden)
	}
	trimmed := strings.TrimSpace(rule)
	action, target, ok := splitPermissionRule(trimmed)
	if !ok || !allowedDenyPermissionActions[action] || target == "" {
		return fmt.Errorf("%w: invalid permission request %q", ErrActionForbidden, rule)
	}
	for _, dr := range e.deniedPermissions {
		if dr.action != action {
			continue
		}
		if e.matchDenyPermissionTarget(dr.action, dr.target, target) {
			return fmt.Errorf("%w: permission %q is denied by rule %q for role %q", ErrActionForbidden, trimmed, dr.raw, e.role)
		}
	}
	return nil
}

func (e *Enforcer) matchDeniedToolPermission(toolName string) (string, bool) {
	for _, dr := range e.deniedPermissions {
		if dr.target != "*" {
			continue
		}
		switch dr.action {
		case "read_file":
			if toolName == "read_file" {
				return dr.raw, true
			}
		case "write_file":
			if toolName == "write_file" || toolName == "edit_file" {
				return dr.raw, true
			}
		case "command":
			if toolName == "run_command" {
				return dr.raw, true
			}
		case "mcp":
			if toolName == "call_mcp_tool" {
				return dr.raw, true
			}
		}
	}
	return "", false
}

func (e *Enforcer) matchDeniedPathPermission(op acp.FileOp, p string) (string, bool) {
	if len(e.deniedPermissions) == 0 {
		return "", false
	}
	wantAction := "read_file"
	if op == acp.FileOpWrite {
		wantAction = "write_file"
	}
	candidates := e.relativePathCandidates(p)
	for _, dr := range e.deniedPermissions {
		if dr.action != wantAction {
			continue
		}
		if dr.target == "*" {
			return dr.raw, true
		}
		normTarget := strings.ReplaceAll(dr.target, "\\", "/")
		for _, cand := range candidates {
			if strings.EqualFold(normTarget, cand) || matchGlobCaseInsensitive(normTarget, cand) {
				return dr.raw, true
			}
		}
	}
	return "", false
}

func (e *Enforcer) relativePathCandidates(p string) []string {
	cleaned := filepath.Clean(p)
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimPrefix(s, "./")
		if s == "" || s == "." || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	addWithZoneStrip := func(slash string) {
		add(slash)
		if sub, ok := stripZonePrefix(slash); ok {
			add(sub)
		}
	}

	if e.workspaceRoot != "" {
		if rel, err := filepath.Rel(e.workspaceRoot, cleaned); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			addWithZoneStrip(filepath.ToSlash(rel))
		}
	}
	if len(out) == 0 {
		addWithZoneStrip(filepath.ToSlash(cleaned))
	}
	return out
}

func stripZonePrefix(slash string) (string, bool) {
	parts := strings.SplitN(slash, "/", 4)
	if len(parts) >= 3 && strings.EqualFold(parts[0], ".worktrees") && parts[1] != "" {
		return strings.Join(parts[2:], "/"), true
	}
	if len(parts) >= 4 && strings.EqualFold(parts[0], ".office") &&
		(strings.EqualFold(parts[1], "desks") || strings.EqualFold(parts[1], "handoff")) &&
		parts[2] != "" {
		return parts[3], true
	}
	return "", false
}

func (e *Enforcer) permissionPathCandidates(reqTarget string) []string {
	norm := strings.ReplaceAll(strings.TrimSpace(reqTarget), "\\", "/")
	cleaned := strings.TrimPrefix(path.Clean(norm), "./")
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		s = strings.TrimPrefix(strings.ReplaceAll(s, "\\", "/"), "./")
		if s == "" || s == "." || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
		if sub, ok := stripZonePrefix(s); ok && !seen[sub] {
			seen[sub] = true
			out = append(out, sub)
		}
	}

	add(cleaned)

	// Detect absolute paths (POSIX leading '/' or Windows drive prefix).
	isAbs := filepath.IsAbs(reqTarget) || strings.HasPrefix(norm, "/") ||
		(len(norm) >= 2 && ((norm[0] >= 'a' && norm[0] <= 'z') || (norm[0] >= 'A' && norm[0] <= 'Z')) && norm[1] == ':')
	hasGlob := strings.ContainsAny(cleaned, "*?[]")

	if isAbs {
		target := filepath.FromSlash(norm)
		if !hasGlob {
			if resolved, err := territory.ResolveRealPath(target); err == nil {
				for _, cand := range e.relativePathCandidates(resolved) {
					add(cand)
				}
			}
		}
		for _, cand := range e.relativePathCandidates(target) {
			add(cand)
		}
	} else if e.workspaceRoot != "" && !hasGlob && !strings.HasPrefix(cleaned, "..") {
		// Check direct workspace-relative path (e.g. .worktrees/CO-012/internal/alias/key.go).
		if resolved, err := territory.ResolveRealPath(filepath.Join(e.workspaceRoot, filepath.FromSlash(cleaned))); err == nil {
			for _, cand := range e.relativePathCandidates(resolved) {
				add(cand)
			}
		}
		// Check inside active worktrees when request omits .worktrees/<wt>/ prefix
		// (e.g. internal/alias/key.go where internal/alias is a symlink inside CO-012).
		if _, hasZone := stripZonePrefix(cleaned); !hasZone {
			wtDir := filepath.Join(e.workspaceRoot, ".worktrees")
			if entries, err := os.ReadDir(wtDir); err == nil {
				for _, ent := range entries {
					if !ent.IsDir() {
						continue
					}
					candidate := filepath.Join(wtDir, ent.Name(), filepath.FromSlash(cleaned))
					if _, statErr := os.Lstat(candidate); statErr != nil {
						continue
					}
					if resolved, rErr := territory.ResolveRealPath(candidate); rErr == nil {
						for _, cand := range e.relativePathCandidates(resolved) {
							add(cand)
						}
					}
				}
			}
		}
	}
	return out
}

func (e *Enforcer) matchDenyPermissionTarget(action, denyTarget, reqTarget string) bool {
	if denyTarget == "*" {
		return true
	}
	switch action {
	case "read_file", "write_file":
		normDeny := strings.TrimPrefix(path.Clean(strings.ReplaceAll(strings.TrimSpace(denyTarget), "\\", "/")), "./")
		for _, cand := range e.permissionPathCandidates(reqTarget) {
			if strings.EqualFold(normDeny, cand) || matchGlobCaseInsensitive(normDeny, cand) {
				return true
			}
		}
		return false
	case "command", "unsandboxed":
		normDeny := normalizeCommandSegment(denyTarget)
		if normDeny == "" {
			return false
		}
		for _, seg := range splitShellSegments(reqTarget) {
			normSeg := normalizeCommandSegment(seg)
			if normSeg == normDeny || strings.HasPrefix(normSeg, normDeny+" ") {
				return true
			}
		}
		return false
	case "read_url", "execute_url":
		return matchURLDenyPrefix(denyTarget, reqTarget)
	default:
		normDeny := normalizeCommandSegment(denyTarget)
		normReq := normalizeCommandSegment(reqTarget)
		return normReq == normDeny || strings.HasPrefix(normReq, normDeny+" ")
	}
}

func normalizeCommandSegment(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func splitShellSegments(cmd string) []string {
	var segments []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segments = append(segments, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(cmd) {
				cur.WriteByte(ch)
				i++
				cur.WriteByte(cmd[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case ';', '\n', '\r':
			flush()
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				flush()
				i++
			} else {
				flush()
			}
		case '|':
			flush()
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				i++
			}
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return segments
}

func matchURLDenyPrefix(denyTarget, reqTarget string) bool {
	d := strings.ToLower(strings.TrimRight(strings.TrimSpace(denyTarget), "/"))
	r := strings.ToLower(strings.TrimSpace(reqTarget))
	if d == "" || r == "" {
		return false
	}
	if r == d {
		return true
	}
	if !strings.HasPrefix(r, d) {
		return false
	}
	next := r[len(d)]
	return next == '/' || next == '?' || next == '#' || next == ':'
}

// AuthorizeSubagent enforces subagents.allowed, subagents.max_depth, and
// subagents.down_tier_models when delegating a subtask.
func (e *Enforcer) AuthorizeSubagent(depth int, modelSlug string) error {
	if e == nil {
		return fmt.Errorf("%w: no charter enforcer configured", ErrActionForbidden)
	}
	if !e.subagents.Allowed {
		return fmt.Errorf("%w: role %q is not permitted to spawn subagents", ErrActionForbidden, e.role)
	}
	if depth < 1 || depth > e.subagents.MaxDepth {
		return fmt.Errorf("%w: subagent depth %d outside allowed range [1, %d] for role %q", ErrActionForbidden, depth, e.subagents.MaxDepth, e.role)
	}
	slug := strings.TrimSpace(modelSlug)
	if !IsValidModel(slug) || !e.downTierModels[slug] {
		return fmt.Errorf("%w: subagent model %q is not in down_tier_models for role %q", ErrActionForbidden, modelSlug, e.role)
	}
	return nil
}
