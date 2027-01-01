package charter

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jbrinkman/kairon/internal/acp"
	"github.com/jbrinkman/kairon/internal/territory"
)

type parsedDenyRule struct {
	raw    string
	action string
	target string
	re     *regexp.Regexp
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
	assignedWorktrees []string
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
		var compiledRe *regexp.Regexp
		if action == "command" || action == "unsandboxed" {
			if pattern, isRegex := parseRegexDenyTarget(target); isRegex {
				re, reErr := regexp.Compile(pattern)
				if reErr != nil {
					return nil, fmt.Errorf("%w: invalid regex in denied permission rule %q: %v", ErrInvalidCharter, raw, reErr)
				}
				compiledRe = re
			}
		} else if action == "read_file" || action == "write_file" {
			normTarget, normErr := normalizeDenyFileTarget(target)
			if normErr != nil {
				return nil, fmt.Errorf("%w: invalid file target in denied permission rule %q: %v", ErrInvalidCharter, raw, normErr)
			}
			target = normTarget
		}
		deniedPerms = append(deniedPerms, parsedDenyRule{
			raw:    trimmed,
			action: action,
			target: target,
			re:     compiledRe,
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
	assignedWT, wtErr := resolveEffectiveWorktrees(compiled.TerritoryPolicy.Role, compiled.TerritoryPolicy.ActiveTickets, compiled.TerritoryPolicy.AllowedWorktrees)
	if wtErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCharter, wtErr)
	}
	if len(assignedWT) == 1 && assignedWT[0] == "*" {
		assignedWT = nil
	}

	return &Enforcer{
		role:              compiled.Role,
		workspaceRoot:     wsRoot,
		assignedWorktrees: assignedWT,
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
		if e.matchDenyPermissionRule(dr, target) {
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
	rawNorm := strings.ReplaceAll(strings.TrimSpace(reqTarget), "\\", "/")
	cleaned := strings.TrimPrefix(path.Clean(rawNorm), "./")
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
	isAbs := filepath.IsAbs(reqTarget) || strings.HasPrefix(rawNorm, "/") || hasWindowsDrivePrefix(rawNorm)
	hasGlob := strings.ContainsAny(rawNorm, "*?[]")

	if isAbs {
		target := filepath.FromSlash(rawNorm)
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
	} else if e.workspaceRoot != "" && !hasGlob && rawNorm != "" {
		// Concatenate raw without filepath.Join/path.Clean so symlinks followed by ".."
		// are resolved left-to-right by territory.ResolveRealPath before collapsing "..".
		rawRel := filepath.FromSlash(rawNorm)
		directRaw := e.workspaceRoot + string(filepath.Separator) + rawRel
		if resolved, err := territory.ResolveRealPath(directRaw); err == nil {
			for _, cand := range e.relativePathCandidates(resolved) {
				add(cand)
			}
		}
		// Check only assigned worktrees (never scan unassigned peer worktrees) when
		// the request omits the .worktrees/<wt>/ prefix. Do not gate on os.Lstat so
		// nonexistent leaf files through symlinked directories are still caught.
		if _, hasZone := stripZonePrefix(cleaned); !hasZone && len(e.assignedWorktrees) > 0 {
			for _, wt := range e.assignedWorktrees {
				wtRaw := filepath.Join(e.workspaceRoot, ".worktrees", wt) + string(filepath.Separator) + rawRel
				if resolved, rErr := territory.ResolveRealPath(wtRaw); rErr == nil {
					for _, cand := range e.relativePathCandidates(resolved) {
						add(cand)
					}
				}
			}
		}
	}
	return out
}

func (e *Enforcer) matchDenyPermissionRule(dr parsedDenyRule, reqTarget string) bool {
	if dr.target == "*" {
		return true
	}
	switch dr.action {
	case "read_file", "write_file":
		normDeny := dr.target
		for _, cand := range e.permissionPathCandidates(reqTarget) {
			if strings.EqualFold(normDeny, cand) || matchGlobCaseInsensitive(normDeny, cand) {
				return true
			}
		}
		return false
	case "command", "unsandboxed":
		if dr.re != nil {
			trimmedReq := strings.TrimSpace(reqTarget)
			collapsedReq := strings.Join(strings.Fields(trimmedReq), " ")
			if dr.re.MatchString(trimmedReq) || dr.re.MatchString(collapsedReq) {
				return true
			}
			for _, seg := range splitShellSegments(reqTarget) {
				collapsedSeg := strings.Join(strings.Fields(seg), " ")
				if dr.re.MatchString(seg) || dr.re.MatchString(collapsedSeg) {
					return true
				}
			}
			return false
		}
		denySegs := splitShellSegmentsWithSeps(dr.target)
		if len(denySegs) == 0 {
			return false
		}
		reqSegs := splitShellSegmentsWithSeps(reqTarget)
		if len(denySegs) == 1 {
			normDeny := normalizeCommandSegment(denySegs[0].text)
			if normDeny == "" {
				return false
			}
			for _, seg := range reqSegs {
				normSeg := normalizeCommandSegment(seg.text)
				if normSeg == normDeny || strings.HasPrefix(normSeg, normDeny+" ") {
					return true
				}
			}
			return false
		}
		return matchCompoundCommandSegments(denySegs, reqSegs)
	case "read_url", "execute_url":
		return matchURLDenyPrefix(dr.target, reqTarget)
	default:
		normDeny := normalizeCommandSegment(dr.target)
		normReq := normalizeCommandSegment(reqTarget)
		return normReq == normDeny || strings.HasPrefix(normReq, normDeny+" ")
	}
}

func normalizeCommandSegment(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

type shellSegment struct {
	sep  string
	text string
}

func matchCompoundCommandSegments(denySegs, reqSegs []shellSegment) bool {
	if len(denySegs) == 0 || len(reqSegs) < len(denySegs) {
		return false
	}
	for start := 0; start <= len(reqSegs)-len(denySegs); start++ {
		matched := true
		for k := 0; k < len(denySegs); k++ {
			if k > 0 && reqSegs[start+k].sep != denySegs[k].sep {
				matched = false
				break
			}
			normD := normalizeCommandSegment(denySegs[k].text)
			normR := normalizeCommandSegment(reqSegs[start+k].text)
			if k < len(denySegs)-1 {
				if normR != normD {
					matched = false
					break
				}
			} else {
				if normR != normD && !strings.HasPrefix(normR, normD+" ") {
					matched = false
					break
				}
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func splitShellSegments(cmd string) []string {
	parts := splitShellSegmentsWithSeps(cmd)
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = p.text
	}
	return out
}

func splitShellSegmentsWithSeps(cmd string) []shellSegment {
	var segments []shellSegment
	var cur strings.Builder
	var quote byte
	pendingSep := ""
	flush := func(nextSep string) {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segments = append(segments, shellSegment{sep: pendingSep, text: s})
		}
		cur.Reset()
		pendingSep = nextSep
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
		if ch == '\\' && i+1 < len(cmd) {
			cur.WriteByte(ch)
			i++
			cur.WriteByte(cmd[i])
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case ';':
			flush(";")
		case '\n', '\r':
			flush("\n")
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				flush("&&")
				i++
			} else {
				flush("&")
			}
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				flush("||")
				i++
			} else {
				flush("|")
			}
		default:
			cur.WriteByte(ch)
		}
	}
	flush("")
	return segments
}

func normalizeDenyURL(raw string) (*url.URL, string, string, string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, "", "", "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, "", "", "", false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.User = nil
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		u.Host = "[" + hostname + "]"
	} else {
		u.Host = hostname
	}
	cleanP := "/"
	if u.Path != "" {
		cleanP = path.Clean(u.Path)
		if !strings.HasPrefix(cleanP, "/") {
			cleanP = "/" + cleanP
		}
	}
	return u, hostname, port, cleanP, true
}

func matchURLDenyPrefix(denyTarget, reqTarget string) bool {
	du, dHost, dPort, dPath, dOK := normalizeDenyURL(denyTarget)
	ru, rHost, rPort, rPath, rOK := normalizeDenyURL(reqTarget)
	if dOK && rOK {
		if ru.Scheme != du.Scheme || rHost != dHost {
			return false
		}
		if dPort != "" && rPort != dPort {
			return false
		}
		denyPrefix := strings.TrimRight(dPath, "/")
		if denyPrefix != "" && rPath != denyPrefix && !strings.HasPrefix(rPath, denyPrefix+"/") {
			return false
		}
		if du.RawQuery != "" && ru.RawQuery != du.RawQuery && !strings.HasPrefix(ru.RawQuery, du.RawQuery+"&") {
			return false
		}
		return true
	}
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
