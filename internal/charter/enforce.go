package charter

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/jbrinkman/kairon/internal/acp"
	"github.com/jbrinkman/kairon/internal/territory"
)

// Enforcer enforces a compiled role charter in Go code:
//   - File read/write paths via internal/territory.PathAuthorizer (including
//     every forbidden_glob from both territory and forbidden rules)
//   - Tool allowlist and forbidden tools
//   - Governance action denials (e.g. pr.merge, ticket.close, qa.override)
//   - Subagent delegation depth and allowed down-tier model slugs
//
// All fields are immutable after construction so concurrent calls are race-free.
type Enforcer struct {
	role           string
	pathAuth       *territory.PathAuthorizer
	allowedTools   map[string]bool
	forbiddenTools map[string]bool
	deniedActions  map[string]bool
	subagents      SubagentSpec
	downTierModels map[string]bool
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

	return &Enforcer{
		role:           compiled.Role,
		pathAuth:       pa,
		allowedTools:   allowedTools,
		forbiddenTools: forbiddenTools,
		deniedActions:  deniedActions,
		subagents:      cloneSubagentSpec(compiled.Subagents),
		downTierModels: downTier,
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
	return e.pathAuth.AuthorizePath(ctx, op, p)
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
func (e *Enforcer) AuthorizeAction(action string) error {
	if e == nil {
		return fmt.Errorf("%w: no charter enforcer configured", ErrActionForbidden)
	}
	if !actionIDRe.MatchString(action) {
		return fmt.Errorf("%w: invalid action identifier %q", ErrActionForbidden, action)
	}
	if e.deniedActions[action] {
		return fmt.Errorf("%w: action %q is denied for role %q", ErrActionForbidden, action, e.role)
	}
	return nil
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
