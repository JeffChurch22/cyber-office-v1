package charter

import (
	"context"
	"fmt"
	"os"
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
	if abs, absErr := filepath.Abs(wsRoot); absErr == nil {
		wsRoot = abs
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
	if rule, denied := e.matchDeniedPathPermission(op, p); denied {
		return fmt.Errorf("%w: %w: path %q denied by %s", acp.ErrPathDenied, ErrActionForbidden, p, rule)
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
		if matchDenyPermissionTarget(dr.action, dr.target, target) {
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
		case "command", "unsandboxed":
			if toolName == "run_command" {
				return dr.raw, true
			}
		case "read_url", "execute_url":
			if toolName == "search_web" {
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
	if e.workspaceRoot != "" {
		if rel, err := filepath.Rel(e.workspaceRoot, cleaned); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			slash := filepath.ToSlash(rel)
			out = append(out, slash)
			parts := strings.SplitN(slash, "/", 3)
			if len(parts) == 3 && parts[0] == ".worktrees" {
				out = append(out, parts[2])
			}
		}
	}
	if len(out) == 0 {
		out = append(out, filepath.ToSlash(cleaned))
	}
	return out
}

func matchDenyPermissionTarget(action, denyTarget, reqTarget string) bool {
	if denyTarget == "*" {
		return true
	}
	if action == "read_file" || action == "write_file" {
		normDeny := strings.ReplaceAll(denyTarget, "\\", "/")
		normReq := strings.ReplaceAll(reqTarget, "\\", "/")
		return strings.EqualFold(normDeny, normReq) || matchGlobCaseInsensitive(normDeny, normReq)
	}
	return strings.EqualFold(denyTarget, reqTarget) || strings.HasPrefix(strings.ToLower(reqTarget), strings.ToLower(denyTarget)+" ")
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
