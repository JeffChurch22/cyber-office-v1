package charter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/jbrinkman/kairon/internal/config"
	"github.com/jbrinkman/kairon/internal/eval"
	"github.com/jbrinkman/kairon/internal/territory"
)

// CompileOptions configures runtime bindings and optional non-authoritative
// personality styling for charter compilation.
type CompileOptions struct {
	WorkspaceRoot    string
	SeatID           string
	ActiveTickets    []string
	AllowedWorktrees []string
	HandoffLock      territory.HandoffLockChecker
	GrantChecker     territory.GrantChecker
	// Personality is optional and strictly isolated from permissions and
	// territory compilation; BuildPermissions and BuildTerritoryPolicy never
	// receive it.
	Personality *PersonalityOverlay
}

// TerritoryBuildOptions binds a charter's static territory globs to a concrete
// workspace, seat, and active ticket set.
type TerritoryBuildOptions struct {
	WorkspaceRoot    string
	SeatID           string
	ActiveTickets    []string
	AllowedWorktrees []string
	HandoffLock      territory.HandoffLockChecker
	GrantChecker     territory.GrantChecker
}

// PermissionsDocument matches the agy --settings JSON schema used to enforce
// scoped permissions.allow and permissions.deny rules. All emitted file globs
// are anchored relative to the workspace root (territory globs under
// .worktrees/<wt>/... and private desks under .office/desks/<seat>/...).
type PermissionsDocument struct {
	AgentMode               string           `json:"agentMode"`
	ToolPermission          string           `json:"toolPermission"`
	AllowNonWorkspaceAccess bool             `json:"allowNonWorkspaceAccess"`
	Permissions             PermissionsBlock `json:"permissions"`
}

// PermissionsBlock holds sorted, deduplicated agy permission allow/deny rules.
type PermissionsBlock struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// CompiledCharter is the deterministic output of compiling one charter.yaml.
type CompiledCharter struct {
	Role               string
	AgentRelPath       string
	PermissionsRelPath string
	AgentMarkdown      string
	Permissions        PermissionsDocument
	PermissionsJSON    []byte
	TerritoryPolicy    territory.Policy
	AllowedTools       []string
	ForbiddenTools     []string
	DeniedActions      []string
	DeniedPermissions  []string
	Model              ModelSpec
	Budget             BudgetSpec
	Subagents          SubagentSpec
}

type agentFrontmatter struct {
	Name                     string   `yaml:"name"`
	Description              string   `yaml:"description"`
	Tools                    []string `yaml:"tools"`
	ExcludeDefaultComponents bool     `yaml:"excludeDefaultComponents"`
	MainAgent                bool     `yaml:"mainAgent"`
	Subagent                 bool     `yaml:"subagent"`
	Model                    string   `yaml:"model"`
	CommandExecutionPolicy   string   `yaml:"commandExecutionPolicy"`
}

// Compile validates c (and optional opts.Personality) and deterministically
// emits the Antigravity agent.md, agy permissions.json, and
// internal/territory.Policy struct.
func Compile(c Charter, opts CompileOptions) (*CompiledCharter, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	var personaLines []string
	if opts.Personality != nil {
		if err := opts.Personality.Validate(); err != nil {
			return nil, err
		}
		personaLines = opts.Personality.renderLines()
	}

	permDoc, permJSON, err := buildPermissionsWithOptions(c, opts.SeatID, opts.ActiveTickets, opts.AllowedWorktrees)
	if err != nil {
		return nil, err
	}

	tPolicy, err := BuildTerritoryPolicy(c, TerritoryBuildOptions{
		WorkspaceRoot:    opts.WorkspaceRoot,
		SeatID:           opts.SeatID,
		ActiveTickets:    opts.ActiveTickets,
		AllowedWorktrees: opts.AllowedWorktrees,
		HandoffLock:      opts.HandoffLock,
		GrantChecker:     opts.GrantChecker,
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.WorkspaceRoot) != "" {
		if _, err := territory.NewPathAuthorizer(tPolicy); err != nil {
			return nil, fmt.Errorf("%w: territory policy validation failed: %v", ErrInvalidCharter, err)
		}
	}

	agentMD, err := renderAgentMarkdown(c, personaLines)
	if err != nil {
		return nil, err
	}

	return &CompiledCharter{
		Role:               c.Role,
		AgentRelPath:       path.Join(".agents", "agents", c.Role, "agent.md"),
		PermissionsRelPath: path.Join(".agents", "agents", c.Role, "permissions.json"),
		AgentMarkdown:      agentMD,
		Permissions:        permDoc,
		PermissionsJSON:    permJSON,
		TerritoryPolicy:    tPolicy,
		AllowedTools:       sortedUnique(c.Tools),
		ForbiddenTools:     collectForbiddenTools(c),
		DeniedActions:      collectDeniedActions(c),
		DeniedPermissions:  collectDeniedPermissions(c),
		Model:              cloneModelSpec(c.Model),
		Budget:             c.Budget,
		Subagents:          cloneSubagentSpec(c.Subagents),
	}, nil
}

// CompileFiles loads charterPath (and optional separate personalityPath when
// non-empty) and compiles them into a CompiledCharter.
func CompileFiles(charterPath, personalityPath string, opts CompileOptions) (*CompiledCharter, error) {
	c, err := LoadCharterFile(charterPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(personalityPath) != "" {
		p, err := LoadPersonalityFile(personalityPath)
		if err != nil {
			return nil, err
		}
		opts.Personality = &p
	}
	return Compile(c, opts)
}

// BuildPermissions deterministically compiles a Charter into an agy
// permissions.json document using c.Role as the seat ID and "*" as the
// worktree anchor. It accepts only Charter so personality overlays can never
// affect emitted permissions.
func BuildPermissions(c Charter) (PermissionsDocument, []byte, error) {
	return buildPermissionsWithOptions(c, "", nil, nil)
}

// BuildPermissionsForSeat deterministically compiles a Charter into an agy
// permissions.json document keyed to seatID (defaulting to c.Role) and anchored
// to allowedWorktrees (defaulting to "*" when empty).
func BuildPermissionsForSeat(c Charter, seatID string, allowedWorktrees []string) (PermissionsDocument, []byte, error) {
	return buildPermissionsWithOptions(c, seatID, nil, allowedWorktrees)
}

func resolveEffectiveWorktrees(tRole territory.Role, activeTickets, allowedWorktrees []string) ([]string, error) {
	var worktrees []string
	if len(allowedWorktrees) > 0 {
		worktrees = sortedUnique(allowedWorktrees)
	} else if len(activeTickets) > 0 {
		expanded := make([]string, 0, len(activeTickets))
		for _, ticket := range activeTickets {
			t := strings.TrimSpace(ticket)
			if t == "" {
				continue
			}
			if tRole == territory.RoleContractor {
				expanded = append(expanded, "contractor-"+t)
			} else {
				expanded = append(expanded, t)
			}
		}
		worktrees = sortedUnique(expanded)
	}
	if len(worktrees) == 0 {
		worktrees = []string{"*"}
	}
	for _, wt := range worktrees {
		if wt != "*" && (wt == "." || wt == ".." || strings.ContainsAny(wt, "/\\\x00")) {
			return nil, fmt.Errorf("%w: invalid worktree anchor %q", ErrInvalidCharter, wt)
		}
	}
	return worktrees, nil
}

func validateCompiledZoneTarget(label, target, seatID string, tRole territory.Role, worktrees []string) error {
	norm := strings.TrimSuffix(strings.ReplaceAll(strings.TrimSpace(target), "\\", "/"), "/")
	lower := strings.ToLower(norm)
	if strings.HasPrefix(lower, ".office/desks/") {
		if tRole == territory.RoleContractor {
			return fmt.Errorf("%w: contractor role cannot access desk via %s %q", ErrInvalidCharter, label, target)
		}
		rest := strings.TrimPrefix(lower, ".office/desks/")
		deskSeg := strings.SplitN(rest, "/", 2)[0]
		if deskSeg != strings.ToLower(seatID) {
			return fmt.Errorf("%w: %s %q targets peer desk %q (expected %q)", ErrInvalidCharter, label, target, deskSeg, seatID)
		}
		return nil
	}
	if strings.HasPrefix(lower, ".worktrees/") {
		rest := strings.TrimPrefix(lower, ".worktrees/")
		wtSeg := strings.SplitN(rest, "/", 2)[0]
		isBound := len(worktrees) > 0 && !(len(worktrees) == 1 && worktrees[0] == "*")
		if isBound {
			matched := false
			for _, wt := range worktrees {
				if strings.EqualFold(wt, wtSeg) {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("%w: %s %q targets unassigned worktree %q (allowed: %v)", ErrInvalidCharter, label, target, wtSeg, worktrees)
			}
		}
	}
	return nil
}

func buildPermissionsWithOptions(c Charter, rawSeatID string, activeTickets, allowedWorktrees []string) (PermissionsDocument, []byte, error) {
	if err := c.Validate(); err != nil {
		return PermissionsDocument{}, nil, err
	}

	seatID := strings.TrimSpace(rawSeatID)
	if seatID == "" {
		seatID = c.Role
	}
	if !kebabIDRe.MatchString(seatID) {
		return PermissionsDocument{}, nil, fmt.Errorf("%w: seat_id %q must be lowercase kebab-case", ErrInvalidCharter, seatID)
	}

	tRole, err := c.EffectiveTerritoryRole()
	if err != nil {
		return PermissionsDocument{}, nil, err
	}

	worktrees, err := resolveEffectiveWorktrees(tRole, activeTickets, allowedWorktrees)
	if err != nil {
		return PermissionsDocument{}, nil, err
	}

	toolSet := make(map[string]bool, len(c.Tools))
	for _, t := range c.Tools {
		toolSet[t] = true
	}

	mergedForbidden := collectMergedForbiddenGlobs(c)

	var allow []string
	var deny []string

	if toolSet["read_file"] {
		for _, g := range sortedUnique(c.Territory.ReadGlobs) {
			if err := validateCompiledZoneTarget("territory.read_globs", g, seatID, tRole, worktrees); err != nil {
				return PermissionsDocument{}, nil, err
			}
			for _, anchored := range anchorTerritoryGlob(worktrees, g) {
				rule := fmt.Sprintf("read_file(%s)", anchored)
				if err := config.ValidatePermissionRule(rule); err != nil {
					return PermissionsDocument{}, nil, fmt.Errorf("%w: generated read rule %q: %v", ErrInvalidCharter, rule, err)
				}
				allow = append(allow, rule)
			}
		}
		if tRole != territory.RoleContractor {
			deskGlob := fmt.Sprintf(".office/desks/%s/**", seatID)
			if !isGlobCoveredByForbidden(deskGlob, mergedForbidden) {
				deskRule := fmt.Sprintf("read_file(%s)", deskGlob)
				if err := config.ValidatePermissionRule(deskRule); err != nil {
					return PermissionsDocument{}, nil, fmt.Errorf("%w: generated desk read rule %q: %v", ErrInvalidCharter, deskRule, err)
				}
				allow = append(allow, deskRule)
			}
		}
	} else {
		deny = append(deny, "read_file(*)")
	}

	if toolSet["write_file"] || toolSet["edit_file"] {
		for _, g := range sortedUnique(c.Territory.WriteGlobs) {
			if err := validateCompiledZoneTarget("territory.write_globs", g, seatID, tRole, worktrees); err != nil {
				return PermissionsDocument{}, nil, err
			}
			for _, anchored := range anchorTerritoryGlob(worktrees, g) {
				rule := fmt.Sprintf("write_file(%s)", anchored)
				if err := config.ValidatePermissionRule(rule); err != nil {
					return PermissionsDocument{}, nil, fmt.Errorf("%w: generated write rule %q: %v", ErrInvalidCharter, rule, err)
				}
				allow = append(allow, rule)
			}
		}
		if tRole != territory.RoleContractor {
			deskGlob := fmt.Sprintf(".office/desks/%s/**", seatID)
			if !isGlobCoveredByForbidden(deskGlob, mergedForbidden) {
				deskRule := fmt.Sprintf("write_file(%s)", deskGlob)
				if err := config.ValidatePermissionRule(deskRule); err != nil {
					return PermissionsDocument{}, nil, fmt.Errorf("%w: generated desk rule %q: %v", ErrInvalidCharter, deskRule, err)
				}
				allow = append(allow, deskRule)
			}
		}
	} else {
		deny = append(deny, "write_file(*)")
	}

	if !toolSet["run_command"] {
		deny = append(deny, "command(*)", "unsandboxed(*)")
	}
	if !toolSet["search_web"] {
		deny = append(deny, "read_url(*)", "execute_url(*)")
	}
	if !toolSet["call_mcp_tool"] {
		deny = append(deny, "mcp(*)")
	}

	for _, raw := range c.PermissionsAllow {
		trimmed := strings.TrimSpace(raw)
		if action, target, ok := splitPermissionRule(trimmed); ok && (action == "read_file" || action == "write_file") {
			if err := validateCompiledZoneTarget("permissions_allow", target, seatID, tRole, worktrees); err != nil {
				return PermissionsDocument{}, nil, err
			}
			for _, anchored := range anchorTerritoryGlob(worktrees, target) {
				rule := fmt.Sprintf("%s(%s)", action, anchored)
				if err := config.ValidatePermissionRule(rule); err != nil {
					return PermissionsDocument{}, nil, fmt.Errorf("%w: anchored permissions_allow rule %q: %v", ErrInvalidCharter, rule, err)
				}
				allow = append(allow, rule)
			}
			continue
		}
		allow = append(allow, trimmed)
	}

	for _, fg := range mergedForbidden {
		for _, act := range []string{"read_file", "write_file"} {
			for _, anchored := range anchorForbiddenGlob(worktrees, seatID, tRole, fg) {
				denyRule := fmt.Sprintf("%s(%s)", act, anchored)
				if err := ValidateDenyPermissionRule(denyRule); err != nil {
					return PermissionsDocument{}, nil, fmt.Errorf("%w: generated deny rule %q: %v", ErrInvalidCharter, denyRule, err)
				}
				deny = append(deny, denyRule)
			}
		}
	}
	for _, rule := range c.Forbidden {
		for _, dp := range rule.DenyPermissions {
			trimmed := strings.TrimSpace(dp)
			if err := ValidateDenyPermissionRule(trimmed); err != nil {
				return PermissionsDocument{}, nil, fmt.Errorf("%w: forbidden[%s] deny rule %q: %v", ErrInvalidCharter, rule.ID, trimmed, err)
			}
			if action, target, ok := splitPermissionRule(trimmed); ok && (action == "read_file" || action == "write_file") && target != "*" {
				for _, anchored := range anchorForbiddenGlob(worktrees, seatID, tRole, target) {
					denyRule := fmt.Sprintf("%s(%s)", action, anchored)
					if err := ValidateDenyPermissionRule(denyRule); err != nil {
						return PermissionsDocument{}, nil, fmt.Errorf("%w: forbidden[%s] anchored deny rule %q: %v", ErrInvalidCharter, rule.ID, denyRule, err)
					}
					deny = append(deny, denyRule)
				}
				continue
			}
			if action, target, ok := splitPermissionRule(trimmed); ok && (action == "command" || action == "unsandboxed") {
				if pattern, isRegex := parseRegexDenyTarget(target); isRegex {
					trimmed = fmt.Sprintf("%s(regex:%s)", action, pattern)
				}
			}
			deny = append(deny, trimmed)
		}
	}

	doc := PermissionsDocument{
		AgentMode:               "",
		ToolPermission:          "request-review",
		AllowNonWorkspaceAccess: false,
		Permissions: PermissionsBlock{
			Allow: sortedUnique(allow),
			Deny:  sortedUnique(deny),
		},
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return PermissionsDocument{}, nil, fmt.Errorf("marshal permissions.json: %w", err)
	}
	raw = append(raw, '\n')
	return doc, raw, nil
}

func isWorkspaceZoneAnchored(glob string) bool {
	lower := strings.ToLower(glob)
	return strings.HasPrefix(lower, ".office/") || strings.HasPrefix(lower, ".worktrees/")
}

func anchorTerritoryGlob(worktrees []string, glob string) []string {
	if isWorkspaceZoneAnchored(glob) {
		return []string{glob}
	}
	out := make([]string, 0, len(worktrees))
	for _, wt := range worktrees {
		if isRecursiveBlanketGlob(glob) {
			out = append(out, path.Join(".worktrees", wt, "**"))
		} else {
			out = append(out, path.Join(".worktrees", wt, glob))
		}
	}
	return out
}

func anchorForbiddenGlob(worktrees []string, seatID string, tRole territory.Role, fg string) []string {
	if norm, err := normalizeDenyFileTarget(fg); err == nil {
		fg = norm
	} else {
		fg = strings.TrimPrefix(path.Clean(strings.ReplaceAll(strings.TrimSpace(fg), "\\", "/")), "./")
	}
	if isWorkspaceZoneAnchored(fg) {
		return []string{fg}
	}
	out := make([]string, 0, 2+len(worktrees))
	out = append(out, fg)
	for _, wt := range worktrees {
		out = append(out, path.Join(".worktrees", wt, fg))
	}
	if tRole != territory.RoleContractor && seatID != "" {
		out = append(out, path.Join(".office/desks", seatID, fg))
	}
	return out
}

// BuildTerritoryPolicy deterministically compiles a Charter into an
// internal/territory.Policy struct with every forbidden_glob from both
// territory.forbidden_globs and forbidden[].forbidden_globs merged. It accepts
// only Charter + TerritoryBuildOptions so personality overlays can never alter
// file ownership boundaries.
func BuildTerritoryPolicy(c Charter, opts TerritoryBuildOptions) (territory.Policy, error) {
	if err := c.Validate(); err != nil {
		return territory.Policy{}, err
	}
	tRole, err := c.EffectiveTerritoryRole()
	if err != nil {
		return territory.Policy{}, err
	}
	seatID := strings.TrimSpace(opts.SeatID)
	if seatID == "" {
		seatID = c.Role
	}
	if !kebabIDRe.MatchString(seatID) {
		return territory.Policy{}, fmt.Errorf("%w: seat_id %q must be lowercase kebab-case", ErrInvalidCharter, seatID)
	}

	return territory.Policy{
		WorkspaceRoot:    opts.WorkspaceRoot,
		SeatID:           seatID,
		Role:             tRole,
		Department:       c.Territory.Department,
		ActiveTickets:    append([]string(nil), opts.ActiveTickets...),
		AllowedWorktrees: append([]string(nil), opts.AllowedWorktrees...),
		ReadGlobs:        sortedUnique(c.Territory.ReadGlobs),
		WriteGlobs:       sortedUnique(c.Territory.WriteGlobs),
		ForbiddenGlobs:   collectMergedForbiddenGlobs(c),
		HandoffLock:      opts.HandoffLock,
		GrantChecker:     opts.GrantChecker,
	}, nil
}

// WriteCompiled atomically writes .agents/agents/<role>/agent.md and
// .agents/agents/<role>/permissions.json under outRoot.
func WriteCompiled(outRoot string, compiled *CompiledCharter) (agentPath, permissionsPath string, err error) {
	if compiled == nil {
		return "", "", fmt.Errorf("%w: nil compiled charter", ErrInvalidCharter)
	}
	if strings.TrimSpace(outRoot) == "" {
		return "", "", fmt.Errorf("%w: output root directory is required", ErrInvalidCharter)
	}
	if !kebabIDRe.MatchString(compiled.Role) {
		return "", "", fmt.Errorf("%w: invalid compiled role %q", ErrInvalidCharter, compiled.Role)
	}
	if strings.TrimSpace(compiled.AgentMarkdown) == "" {
		return "", "", fmt.Errorf("%w: compiled agent.md is empty", ErrInvalidCharter)
	}
	if problems := eval.CheckRTCC(compiled.AgentMarkdown); len(problems) > 0 {
		return "", "", fmt.Errorf("%w: %s", ErrRTCCViolation, strings.Join(problems, "; "))
	}
	if len(bytes.TrimSpace(compiled.PermissionsJSON)) == 0 {
		return "", "", fmt.Errorf("%w: compiled permissions.json is empty", ErrInvalidCharter)
	}

	absRoot, err := filepath.Abs(outRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve output root: %w", err)
	}
	roleDir := filepath.Join(absRoot, ".agents", "agents", compiled.Role)
	for _, dir := range []string{
		filepath.Join(absRoot, ".agents"),
		filepath.Join(absRoot, ".agents", "agents"),
		roleDir,
	} {
		if fi, statErr := os.Lstat(dir); statErr == nil {
			if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
				return "", "", fmt.Errorf("%w: output path %q must be a real directory", ErrInvalidCharter, dir)
			}
		}
	}
	if err := os.MkdirAll(roleDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create agent output dir %s: %w", roleDir, err)
	}

	agentPath = filepath.Join(roleDir, "agent.md")
	permissionsPath = filepath.Join(roleDir, "permissions.json")

	if err := writeAtomicFile(agentPath, []byte(compiled.AgentMarkdown), 0o644); err != nil {
		return "", "", fmt.Errorf("write %s: %w", agentPath, err)
	}
	if err := writeAtomicFile(permissionsPath, compiled.PermissionsJSON, 0o644); err != nil {
		return "", "", fmt.Errorf("write %s: %w", permissionsPath, err)
	}
	return agentPath, permissionsPath, nil
}

func renderAgentMarkdown(c Charter, personaNotes []string) (string, error) {
	sortedTools := sortedUnique(c.Tools)
	tier, ok := ModelFrontmatterTier(c.Model.AgySlug)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownModel, c.Model.AgySlug)
	}
	cmdPolicy := "off"
	for _, t := range sortedTools {
		if t == "run_command" {
			cmdPolicy = "sandbox"
			break
		}
	}

	fm := agentFrontmatter{
		Name:                     c.Role,
		Description:              strings.TrimSpace(c.Mission),
		Tools:                    sortedTools,
		ExcludeDefaultComponents: true,
		MainAgent:                true,
		Subagent:                 true,
		Model:                    tier,
		CommandExecutionPolicy:   cmdPolicy,
	}
	var fmBuf bytes.Buffer
	enc := yaml.NewEncoder(&fmBuf)
	enc.SetIndent(2)
	if err := enc.Encode(fm); err != nil {
		return "", fmt.Errorf("encode agent frontmatter: %w", err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("close agent frontmatter encoder: %w", err)
	}

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString(fmBuf.String())
	b.WriteString("---\n\n")

	fmt.Fprintf(&b, "# %s\n\n", c.Role)

	// RTCC Section 1: Role
	b.WriteString("## Role\n\n")
	fmt.Fprintf(&b, "You are `%s`.\n\n", c.Role)
	fmt.Fprintf(&b, "Mission: %s\n\n", strings.TrimSpace(c.Mission))

	// RTCC Section 2: Task
	b.WriteString("## Task\n\n")
	b.WriteString("Authorized responsibilities:\n")
	for _, item := range c.Authority {
		fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(item))
	}
	if len(c.TaskSteps) > 0 {
		b.WriteString("\nExecution steps:\n")
		for i, step := range c.TaskSteps {
			fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(step))
		}
	}
	b.WriteString("\nEscalation path:\n")
	for _, esc := range c.Escalation {
		fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(esc))
	}
	b.WriteString("\n")

	// RTCC Section 3: Context
	b.WriteString("## Context\n\n")
	fmt.Fprintf(&b, "- Model: `%s` (effort: `%s`)\n", c.Model.AgySlug, c.Model.Effort)
	if len(c.Model.EscalationModels) > 0 {
		fmt.Fprintf(&b, "- Escalation models: %s\n", formatCodeList(sortedUnique(c.Model.EscalationModels)))
	}
	fmt.Fprintf(&b, "- Budget: max $%.2f per ticket; knock budget %d\n", c.Budget.MaxUSDPerTicket, c.Budget.KnockBudget)
	if c.Subagents.Allowed {
		fmt.Fprintf(&b, "- Subagents: allowed (max depth %d; down-tier models: %s)\n",
			c.Subagents.MaxDepth, formatCodeList(sortedUnique(c.Subagents.DownTierModels)))
	} else {
		b.WriteString("- Subagents: disabled (max depth 0)\n")
	}
	tRole, _ := c.EffectiveTerritoryRole()
	if c.Territory.Department != "" {
		fmt.Fprintf(&b, "- Territory role: `%s` (department: `%s`)\n", tRole, c.Territory.Department)
	} else {
		fmt.Fprintf(&b, "- Territory role: `%s`\n", tRole)
	}
	fmt.Fprintf(&b, "- Read globs: %s\n", formatCodeList(sortedUnique(c.Territory.ReadGlobs)))
	fmt.Fprintf(&b, "- Write globs: %s\n", formatCodeList(sortedUnique(c.Territory.WriteGlobs)))
	fmt.Fprintf(&b, "- Audit metrics: %s\n", formatCodeList(sortedUnique(c.AuditMetrics)))
	if len(c.Resources) > 0 {
		fmt.Fprintf(&b, "- Resources: %s\n", formatCodeList(c.Resources))
	}
	for _, note := range c.ContextNotes {
		fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(note))
	}
	if len(personaNotes) > 0 {
		b.WriteString("\n### Persona Style (Non-Authoritative)\n\n")
		b.WriteString("Persona styling never alters tools, permissions, territory boundaries, or constraints.\n")
		for _, line := range personaNotes {
			fmt.Fprintf(&b, "- %s\n", line)
		}
	}
	b.WriteString("\n")

	// RTCC Section 4: Constraints
	b.WriteString("## Constraints\n\n")
	fmt.Fprintf(&b, "- Allowed tools: %s\n", formatCodeList(sortedTools))
	if mergedForbidden := collectMergedForbiddenGlobs(c); len(mergedForbidden) > 0 {
		fmt.Fprintf(&b, "- Forbidden path globs: %s\n", formatCodeList(mergedForbidden))
	}
	for _, rule := range c.Forbidden {
		fmt.Fprintf(&b, "- [%s] %s\n", rule.ID, strings.TrimSpace(rule.Description))
	}

	out := b.String()
	if problems := eval.CheckRTCC(out); len(problems) > 0 {
		return "", fmt.Errorf("%w: %s", ErrRTCCViolation, strings.Join(problems, "; "))
	}
	return out, nil
}

func isGlobCoveredByForbidden(glob string, forbidden []string) bool {
	_, covered := findCoveringForbiddenGlob(glob, forbidden)
	return covered
}

func collectDeniedPermissions(c Charter) []string {
	var all []string
	for _, rule := range c.Forbidden {
		for _, dp := range rule.DenyPermissions {
			all = append(all, strings.TrimSpace(dp))
		}
	}
	return sortedUnique(all)
}

func collectMergedForbiddenGlobs(c Charter) []string {
	var all []string
	all = append(all, c.Territory.ForbiddenGlobs...)
	for _, rule := range c.Forbidden {
		all = append(all, rule.ForbiddenGlobs...)
	}
	return sortedUnique(all)
}

func collectForbiddenTools(c Charter) []string {
	var all []string
	for _, rule := range c.Forbidden {
		all = append(all, rule.ForbidTools...)
	}
	return sortedUnique(all)
}

func collectDeniedActions(c Charter) []string {
	var all []string
	for _, rule := range c.Forbidden {
		all = append(all, rule.DenyActions...)
	}
	return sortedUnique(all)
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func formatCodeList(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = "`" + it + "`"
	}
	return strings.Join(quoted, ", ")
}

func cloneModelSpec(m ModelSpec) ModelSpec {
	return ModelSpec{
		AgySlug:          m.AgySlug,
		Effort:           m.Effort,
		EscalationModels: sortedUnique(m.EscalationModels),
	}
}

func cloneSubagentSpec(s SubagentSpec) SubagentSpec {
	return SubagentSpec{
		Allowed:        s.Allowed,
		MaxDepth:       s.MaxDepth,
		DownTierModels: sortedUnique(s.DownTierModels),
	}
}

func writeAtomicFile(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".charter-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func(e error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return e
	}
	if err := tmp.Chmod(perm); err != nil {
		return cleanup(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
