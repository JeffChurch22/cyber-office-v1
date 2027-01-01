package charter

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/jbrinkman/kairon/internal/config"
	"github.com/jbrinkman/kairon/internal/territory"
)

// Sentinel errors returned by charter parsing, validation, compilation, and enforcement.
var (
	ErrInvalidCharter     = errors.New("charter: invalid charter")
	ErrUnknownTool        = errors.New("charter: unknown Antigravity tool")
	ErrUnknownModel       = errors.New("charter: unknown agy model slug")
	ErrInvalidPersonality = errors.New("charter: invalid personality overlay")
	ErrRTCCViolation      = errors.New("charter: compiled prompt failed RTCC heading audit")
	ErrForbiddenConflict  = errors.New("charter: forbidden rule conflicts with allowlist")
	ErrActionForbidden    = errors.New("charter: action forbidden by role charter")
	ErrToolForbidden      = errors.New("charter: tool forbidden by role charter")
)

var (
	kebabIDRe         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	actionIDRe        = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	atxHeadingRe      = regexp.MustCompile(`^ {0,3}#{1,6}([ 	]|$)`)
	frontmatterRe     = regexp.MustCompile(`^[ 	]*---[ 	]*$`)
	setextUnderlineRe = regexp.MustCompile(`^[ 	]*(=+|-+)[ 	]*$`)
	htmlHeadingTagRe  = regexp.MustCompile(`(?i)</?[ 	]*h[1-6]([ 	>]|$)`)
	codeFenceRe       = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
)

// Charter is the strict, auditable role definition loaded from charters/<role>/charter.yaml.
// Personality and visual skin fields are intentionally excluded so they can never alter permissions.
type Charter struct {
	Role             string          `yaml:"role" json:"role"`
	Mission          string          `yaml:"mission" json:"mission"`
	Authority        []string        `yaml:"authority" json:"authority"`
	Tools            []string        `yaml:"tools" json:"tools"`
	Territory        TerritorySpec   `yaml:"territory" json:"territory"`
	Subagents        SubagentSpec    `yaml:"subagents" json:"subagents"`
	Model            ModelSpec       `yaml:"model" json:"model"`
	Budget           BudgetSpec      `yaml:"budget" json:"budget"`
	Escalation       []string        `yaml:"escalation" json:"escalation"`
	Forbidden        []ForbiddenRule `yaml:"forbidden" json:"forbidden"`
	AuditMetrics     []string        `yaml:"audit_metrics" json:"audit_metrics"`
	PermissionsAllow []string        `yaml:"permissions_allow,omitempty" json:"permissions_allow,omitempty"`
	TaskSteps        []string        `yaml:"task_steps,omitempty" json:"task_steps,omitempty"`
	ContextNotes     []string        `yaml:"context_notes,omitempty" json:"context_notes,omitempty"`
	Resources        []string        `yaml:"resources,omitempty" json:"resources,omitempty"`
}

// TerritorySpec defines three-way file access patterns for the role.
type TerritorySpec struct {
	Role           territory.Role `yaml:"role,omitempty" json:"role,omitempty"`
	Department     string         `yaml:"department,omitempty" json:"department,omitempty"`
	ReadGlobs      []string       `yaml:"read_globs" json:"read_globs"`
	WriteGlobs     []string       `yaml:"write_globs" json:"write_globs"`
	ForbiddenGlobs []string       `yaml:"forbidden_globs" json:"forbidden_globs"`
}

// SubagentSpec defines whether and how deeply the role may delegate to down-tier models.
type SubagentSpec struct {
	Allowed        bool     `yaml:"allowed" json:"allowed"`
	MaxDepth       int      `yaml:"max_depth" json:"max_depth"`
	DownTierModels []string `yaml:"down_tier_models" json:"down_tier_models"`
}

// ModelSpec pins the role's Antigravity CLI (`agy`) model slug and reasoning effort.
type ModelSpec struct {
	AgySlug          string   `yaml:"agy_slug" json:"agy_slug"`
	Effort           string   `yaml:"effort" json:"effort"`
	EscalationModels []string `yaml:"escalation_models,omitempty" json:"escalation_models,omitempty"`
}

// BudgetSpec sets per-ticket shadow USD cap and CEO knock budget.
type BudgetSpec struct {
	MaxUSDPerTicket float64 `yaml:"max_usd_per_ticket" json:"max_usd_per_ticket"`
	KnockBudget     int     `yaml:"knock_budget" json:"knock_budget"`
}

// ForbiddenRule pairs a human-readable constraint with at least one Go-enforced
// control (territory glob, agy permission deny rule, forbidden tool, or denied governance action).
type ForbiddenRule struct {
	ID              string   `yaml:"id" json:"id"`
	Description     string   `yaml:"description" json:"description"`
	ForbiddenGlobs  []string `yaml:"forbidden_globs,omitempty" json:"forbidden_globs,omitempty"`
	DenyPermissions []string `yaml:"deny_permissions,omitempty" json:"deny_permissions,omitempty"`
	ForbidTools     []string `yaml:"forbid_tools,omitempty" json:"forbid_tools,omitempty"`
	DenyActions     []string `yaml:"deny_actions,omitempty" json:"deny_actions,omitempty"`
}

// ParseCharter strictly decodes and validates a charter.yaml document.
// It rejects unknown fields, duplicate YAML keys, multi-document YAML, missing
// required sections, unknown Antigravity tools, unknown agy model slugs, and
// forbidden rules lacking Go code enforcement.
func ParseCharter(data []byte) (Charter, error) {
	root, err := parseStrictYAMLMapping(data, ErrInvalidCharter)
	if err != nil {
		return Charter{}, err
	}

	requiredTop := []string{
		"role", "mission", "authority", "tools", "territory",
		"subagents", "model", "budget", "escalation", "forbidden", "audit_metrics",
	}
	topKeys, err := checkRequiredMappingKeys(root, "", requiredTop, ErrInvalidCharter)
	if err != nil {
		return Charter{}, err
	}

	nestedRequired := map[string][]string{
		"territory": {"read_globs", "write_globs", "forbidden_globs"},
		"subagents": {"allowed", "max_depth", "down_tier_models"},
		"model":     {"agy_slug", "effort"},
		"budget":    {"max_usd_per_ticket", "knock_budget"},
	}
	for section, keys := range nestedRequired {
		node := topKeys[section]
		if node == nil || node.Kind != yaml.MappingNode {
			return Charter{}, fmt.Errorf("%w: section %q must be a YAML mapping", ErrInvalidCharter, section)
		}
		if _, err := checkRequiredMappingKeys(node, section+".", keys, ErrInvalidCharter); err != nil {
			return Charter{}, err
		}
	}

	var c Charter
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Charter{}, fmt.Errorf("%w: %v", ErrInvalidCharter, err)
	}
	if err := c.Validate(); err != nil {
		return Charter{}, err
	}
	return c, nil
}

// LoadCharterFile reads and strictly validates a charter.yaml file from disk.
// When the file basename is "charter.yaml", the parent directory name must match charter.Role.
func LoadCharterFile(path string) (Charter, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Charter{}, fmt.Errorf("%w: reading %s: %v", ErrInvalidCharter, path, err)
	}
	c, err := ParseCharter(data)
	if err != nil {
		return Charter{}, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return Charter{}, fmt.Errorf("%w: resolving %s: %v", ErrInvalidCharter, path, err)
	}
	if strings.EqualFold(filepath.Base(absPath), "charter.yaml") {
		dirName := filepath.Base(filepath.Dir(absPath))
		if dirName != c.Role {
			return Charter{}, fmt.Errorf("%w: charter directory %q does not match charter role %q", ErrInvalidCharter, dirName, c.Role)
		}
	}
	return c, nil
}

// EffectiveTerritoryRole returns the explicit territory.role or derives one
// from charter.Role for standard Cyber Office roles.
func (c Charter) EffectiveTerritoryRole() (territory.Role, error) {
	if c.Territory.Role != "" {
		if !territory.IsValidRole(c.Territory.Role) {
			return "", fmt.Errorf("%w: unknown territory.role %q", ErrInvalidCharter, c.Territory.Role)
		}
		return c.Territory.Role, nil
	}
	derived, ok := deriveTerritoryRole(c.Role)
	if !ok || !territory.IsValidRole(derived) {
		return "", fmt.Errorf("%w: territory.role is required for role %q", ErrInvalidCharter, c.Role)
	}
	return derived, nil
}

// Validate checks every schema, catalog, territory, budget, subagent, and
// forbidden-rule invariant on c.
func (c Charter) Validate() error {
	if !kebabIDRe.MatchString(c.Role) {
		return fmt.Errorf("%w: role %q must be lowercase kebab-case (1-64 chars)", ErrInvalidCharter, c.Role)
	}
	if err := validateSafeText("mission", c.Mission, false); err != nil {
		return err
	}
	if err := validateNonEmptyTextList("authority", c.Authority); err != nil {
		return err
	}
	if err := validateNonEmptyTextList("escalation", c.Escalation); err != nil {
		return err
	}
	if err := validateNonEmptyTextList("audit_metrics", c.AuditMetrics); err != nil {
		return err
	}
	if err := validateOptionalTextList("task_steps", c.TaskSteps); err != nil {
		return err
	}
	if err := validateOptionalTextList("context_notes", c.ContextNotes); err != nil {
		return err
	}
	if err := validateOptionalTextList("resources", c.Resources); err != nil {
		return err
	}

	// Validate tools allowlist.
	toolSet := make(map[string]bool, len(c.Tools))
	for _, tool := range c.Tools {
		if !IsValidTool(tool) {
			return fmt.Errorf("%w: %q (valid Antigravity tools: %s)", ErrUnknownTool, tool, strings.Join(ValidTools(), ", "))
		}
		if toolSet[tool] {
			return fmt.Errorf("%w: duplicate tool %q in tools allowlist", ErrInvalidCharter, tool)
		}
		toolSet[tool] = true
	}

	// Validate territory role, department, and globs.
	tRole, err := c.EffectiveTerritoryRole()
	if err != nil {
		return err
	}
	if c.Territory.Department != "" && !kebabIDRe.MatchString(c.Territory.Department) {
		return fmt.Errorf("%w: territory.department %q must be lowercase kebab-case", ErrInvalidCharter, c.Territory.Department)
	}
	if err := validateGlobList("territory.read_globs", c.Territory.ReadGlobs, false); err != nil {
		return err
	}
	for _, rg := range c.Territory.ReadGlobs {
		if err := rejectWorktreePrefixedTerritoryGlob("territory.read_globs", rg); err != nil {
			return err
		}
		if err := validateZonePath("territory.read_globs", rg, tRole); err != nil {
			return err
		}
	}
	if err := validateGlobList("territory.write_globs", c.Territory.WriteGlobs, true); err != nil {
		return err
	}
	for _, wg := range c.Territory.WriteGlobs {
		if err := rejectWorktreePrefixedTerritoryGlob("territory.write_globs", wg); err != nil {
			return err
		}
		if err := validateZonePath("territory.write_globs", wg, tRole); err != nil {
			return err
		}
	}
	if err := validateGlobList("territory.forbidden_globs", c.Territory.ForbiddenGlobs, false); err != nil {
		return err
	}

	// Read-only roles (QA verifier, auditor) cannot declare write permissions.
	if tRole == territory.RoleQAVerifier || tRole == territory.RoleAuditor {
		if len(c.Territory.WriteGlobs) > 0 {
			return fmt.Errorf("%w: read-only territory role %q cannot declare territory.write_globs", ErrInvalidCharter, tRole)
		}
		for _, wt := range []string{"write_file", "edit_file"} {
			if toolSet[wt] {
				return fmt.Errorf("%w: read-only territory role %q cannot allow tool %q", ErrInvalidCharter, tRole, wt)
			}
		}
	}

	// Validate model and effort.
	if err := validateModelSpec(c.Model); err != nil {
		return err
	}

	// Validate subagents.
	if err := validateSubagentSpec(c.Subagents, c.Model.AgySlug, toolSet); err != nil {
		return err
	}

	// Validate budget.
	if math.IsNaN(c.Budget.MaxUSDPerTicket) || math.IsInf(c.Budget.MaxUSDPerTicket, 0) || c.Budget.MaxUSDPerTicket <= 0 {
		return fmt.Errorf("%w: budget.max_usd_per_ticket must be finite and > 0 (got %v)", ErrInvalidCharter, c.Budget.MaxUSDPerTicket)
	}
	if c.Budget.KnockBudget < 0 {
		return fmt.Errorf("%w: budget.knock_budget must be >= 0 (got %d)", ErrInvalidCharter, c.Budget.KnockBudget)
	}

	// Validate optional permissions_allow and ensure every rule is backed by an allowed tool
	// and cannot escape territory.
	allowSet := make(map[string]bool, len(c.PermissionsAllow))
	for _, rawRule := range c.PermissionsAllow {
		rule := strings.TrimSpace(rawRule)
		if err := config.ValidatePermissionRule(rule); err != nil {
			return fmt.Errorf("%w: permissions_allow: %v", ErrInvalidCharter, err)
		}
		if err := checkPermissionMatchesTools(rule, toolSet); err != nil {
			return err
		}
		if action, target, ok := splitPermissionRule(rule); ok && (action == "read_file" || action == "write_file") {
			if err := validateAllowFileTarget(rule, action, target, tRole); err != nil {
				return err
			}
		}
		if allowSet[rule] {
			return fmt.Errorf("%w: duplicate permissions_allow rule %q", ErrInvalidCharter, rule)
		}
		allowSet[rule] = true
		if action, target, ok := splitPermissionRule(rule); ok && (action == "read_file" || action == "write_file") {
			if norm, err := normalizeDenyFileTarget(target); err == nil {
				allowSet[fmt.Sprintf("%s(%s)", action, norm)] = true
			}
		}
	}

	// Validate forbidden rules (every rule must carry code enforcement).
	if len(c.Forbidden) == 0 {
		return fmt.Errorf("%w: forbidden must contain at least one enforced rule", ErrInvalidCharter)
	}
	seenIDs := make(map[string]bool, len(c.Forbidden))
	for _, rule := range c.Forbidden {
		if !kebabIDRe.MatchString(rule.ID) {
			return fmt.Errorf("%w: forbidden rule id %q must be lowercase kebab-case", ErrInvalidCharter, rule.ID)
		}
		if seenIDs[rule.ID] {
			return fmt.Errorf("%w: duplicate forbidden rule id %q", ErrInvalidCharter, rule.ID)
		}
		seenIDs[rule.ID] = true

		if err := validateSafeText("forbidden["+rule.ID+"].description", rule.Description, false); err != nil {
			return err
		}
		enforcedCount := len(rule.ForbiddenGlobs) + len(rule.DenyPermissions) + len(rule.ForbidTools) + len(rule.DenyActions)
		if enforcedCount == 0 {
			return fmt.Errorf("%w: forbidden rule %q has no code enforcement (set at least one of forbidden_globs, deny_permissions, forbid_tools, or deny_actions)", ErrInvalidCharter, rule.ID)
		}
		if err := validateGlobList("forbidden["+rule.ID+"].forbidden_globs", rule.ForbiddenGlobs, false); err != nil {
			return err
		}
		for _, dp := range rule.DenyPermissions {
			trimmed := strings.TrimSpace(dp)
			if err := ValidateDenyPermissionRule(trimmed); err != nil {
				return fmt.Errorf("%w: forbidden[%s].deny_permissions: %v", ErrInvalidCharter, rule.ID, err)
			}
			checkRule := trimmed
			if action, target, ok := splitPermissionRule(trimmed); ok && (action == "read_file" || action == "write_file") {
				if norm, err := normalizeDenyFileTarget(target); err == nil {
					checkRule = fmt.Sprintf("%s(%s)", action, norm)
				}
			}
			if allowSet[trimmed] || allowSet[checkRule] {
				return fmt.Errorf("%w: forbidden[%s] denies %q which is also in permissions_allow", ErrForbiddenConflict, rule.ID, trimmed)
			}
		}
		for _, ft := range rule.ForbidTools {
			if !IsValidTool(ft) {
				return fmt.Errorf("%w: forbidden[%s].forbid_tools: %q", ErrUnknownTool, rule.ID, ft)
			}
			if toolSet[ft] {
				return fmt.Errorf("%w: forbidden[%s] forbids tool %q which is in tools allowlist", ErrForbiddenConflict, rule.ID, ft)
			}
		}
		for _, act := range rule.DenyActions {
			if !actionIDRe.MatchString(act) {
				return fmt.Errorf("%w: forbidden[%s].deny_actions %q must use domain.action syntax (e.g. pr.merge)", ErrInvalidCharter, rule.ID, act)
			}
			if !IsValidAction(act) {
				return fmt.Errorf("%w: forbidden[%s].deny_actions %q is not in the known action catalog (valid: %s)", ErrInvalidCharter, rule.ID, act, strings.Join(ValidActions(), ", "))
			}
		}
	}
	// Check write_globs and file permissions_allow against merged forbidden_globs
	// using normalized, case-insensitive glob coverage matching.
	mergedForbiddenGlobs := collectMergedForbiddenGlobs(c)
	for _, wg := range c.Territory.WriteGlobs {
		if fg, covered := findCoveringForbiddenGlob(wg, mergedForbiddenGlobs); covered {
			return fmt.Errorf("%w: territory.write_globs entry %q is covered by forbidden glob %q", ErrForbiddenConflict, wg, fg)
		}
	}
	for _, rawRule := range c.PermissionsAllow {
		rule := strings.TrimSpace(rawRule)
		action, target, ok := splitPermissionRule(rule)
		if !ok || (action != "read_file" && action != "write_file") {
			continue
		}
		if fg, covered := findCoveringForbiddenGlob(target, mergedForbiddenGlobs); covered {
			return fmt.Errorf("%w: permissions_allow %q targets forbidden glob %q", ErrForbiddenConflict, rule, fg)
		}
		// Desk ownership is deferred to compiler.go where the effective SeatID is known.
		norm := strings.ReplaceAll(target, "\\", "/")
		if strings.HasPrefix(strings.ToLower(norm), ".office/desks/") {
			continue
		}
		// Non-desk file targets must be covered by the role's declared territory globs.
		subTarget := norm
		if sub, ok := stripZonePrefix(norm); ok {
			subTarget = sub
		}
		allowed := c.Territory.ReadGlobs
		if action == "write_file" {
			allowed = c.Territory.WriteGlobs
		}
		if !isCoveredByAnyGlob(subTarget, allowed) && !isCoveredByAnyGlob(norm, allowed) {
			return fmt.Errorf("%w: permissions_allow %q is outside declared territory globs %v", ErrInvalidCharter, rule, allowed)
		}
	}
	return nil
}

func validateModelSpec(m ModelSpec) error {
	info, ok := validAgyModels[m.AgySlug]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownModel, m.AgySlug)
	}
	if !IsValidEffort(m.Effort) {
		return fmt.Errorf("%w: invalid model.effort %q (must be one of none, low, medium, high, xhigh, max)", ErrInvalidCharter, m.Effort)
	}
	if info.effortSuffix != "" && m.Effort != info.effortSuffix {
		return fmt.Errorf("%w: model.agy_slug %q implies effort %q, got %q", ErrInvalidCharter, m.AgySlug, info.effortSuffix, m.Effort)
	}
	seenEsc := make(map[string]bool, len(m.EscalationModels))
	for _, slug := range m.EscalationModels {
		if !IsValidModel(slug) {
			return fmt.Errorf("%w: escalation model %q", ErrUnknownModel, slug)
		}
		if seenEsc[slug] {
			return fmt.Errorf("%w: duplicate model.escalation_models entry %q", ErrInvalidCharter, slug)
		}
		seenEsc[slug] = true
	}
	return nil
}

func validateSubagentSpec(s SubagentSpec, modelSlug string, toolSet map[string]bool) error {
	if s.MaxDepth < 0 {
		return fmt.Errorf("%w: subagents.max_depth must be >= 0 (got %d)", ErrInvalidCharter, s.MaxDepth)
	}
	if !s.Allowed {
		if s.MaxDepth != 0 {
			return fmt.Errorf("%w: subagents.max_depth must be 0 when subagents.allowed is false (got %d)", ErrInvalidCharter, s.MaxDepth)
		}
		if len(s.DownTierModels) > 0 {
			return fmt.Errorf("%w: subagents.down_tier_models must be empty when subagents.allowed is false", ErrInvalidCharter)
		}
		for _, tool := range subagentControlTools {
			if toolSet[tool] {
				return fmt.Errorf("%w: tool %q requires subagents.allowed=true", ErrInvalidCharter, tool)
			}
		}
		return nil
	}
	if !toolSet["invoke_subagent"] {
		return fmt.Errorf("%w: subagents.allowed=true requires tool \"invoke_subagent\"", ErrInvalidCharter)
	}
	if s.MaxDepth < 1 || s.MaxDepth > MaxSubagentDepth {
		return fmt.Errorf("%w: subagents.max_depth must be in [1, %d] when subagents.allowed is true (got %d)", ErrInvalidCharter, MaxSubagentDepth, s.MaxDepth)
	}
	if len(s.DownTierModels) == 0 {
		return fmt.Errorf("%w: subagents.down_tier_models must list at least one valid agy model when subagents.allowed is true", ErrInvalidCharter)
	}
	seen := make(map[string]bool, len(s.DownTierModels))
	for _, slug := range s.DownTierModels {
		if !IsValidModel(slug) {
			return fmt.Errorf("%w: down_tier_model %q", ErrUnknownModel, slug)
		}
		if !IsStrictlyLowerTier(modelSlug, slug) {
			return fmt.Errorf("%w: subagents.down_tier_models entry %q must be strictly lower tier than model.agy_slug %q", ErrInvalidCharter, slug, modelSlug)
		}
		if seen[slug] {
			return fmt.Errorf("%w: duplicate subagents.down_tier_models entry %q", ErrInvalidCharter, slug)
		}
		seen[slug] = true
	}
	return nil
}

func validateGlobList(field string, globs []string, rejectBlanket bool) error {
	seen := make(map[string]bool, len(globs))
	for _, g := range globs {
		if hasControlChar(g) {
			return fmt.Errorf("%w: %s glob %q must not contain control characters or newlines", ErrInvalidCharter, field, g)
		}
		if strings.TrimSpace(g) != g {
			return fmt.Errorf("%w: %s glob %q must not have leading or trailing whitespace", ErrInvalidCharter, field, g)
		}
		if strings.ContainsAny(g, "()") {
			return fmt.Errorf("%w: %s glob %q must not contain parentheses", ErrInvalidCharter, field, g)
		}
		if err := territory.ValidateGlob(g); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidCharter, field, err)
		}
		if rejectBlanket {
			if isBlanketGlob(g) {
				return fmt.Errorf("%w: %s cannot use blanket glob %q; scope write paths explicitly", ErrInvalidCharter, field, g)
			}
			if err := config.ValidatePermissionRule(fmt.Sprintf("write_file(%s)", g)); err != nil {
				return fmt.Errorf("%w: %s glob %q is not a valid scoped write rule: %v", ErrInvalidCharter, field, g, err)
			}
		} else if field == "territory.read_globs" && !isBlanketGlob(g) {
			if err := config.ValidatePermissionRule(fmt.Sprintf("read_file(%s)", g)); err != nil {
				return fmt.Errorf("%w: %s glob %q is not a valid scoped read rule: %v", ErrInvalidCharter, field, g, err)
			}
		} else if field != "territory.read_globs" {
			for _, act := range []string{"read_file", "write_file"} {
				if err := ValidateDenyPermissionRule(fmt.Sprintf("%s(%s)", act, g)); err != nil {
					return fmt.Errorf("%w: %s glob %q produces invalid deny rule: %v", ErrInvalidCharter, field, g, err)
				}
			}
		}
		if seen[g] {
			return fmt.Errorf("%w: duplicate glob %q in %s", ErrInvalidCharter, g, field)
		}
		seen[g] = true
	}
	return nil
}

func isBlanketGlob(g string) bool {
	hasWildcard := false
	for _, r := range g {
		switch r {
		case '*', '?':
			hasWildcard = true
		case '/', '.', ' ', '	':
		default:
			return false
		}
	}
	return hasWildcard
}

// isRecursiveBlanketGlob returns true only for patterns that genuinely match
// every relative path in a tree (e.g. "**", "**/**", "**/*"). Patterns with
// dots (".**", "**/*.*"), single-char wildcards ("?"), or spaces are NOT
// treated as match-all.
func isRecursiveBlanketGlob(g string) bool {
	norm := strings.TrimSpace(strings.ReplaceAll(g, "\\", "/"))
	if norm == "" {
		return false
	}
	parts := strings.Split(norm, "/")
	collapsed := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			return false
		}
		if seg == "**" && len(collapsed) > 0 && collapsed[len(collapsed)-1] == "**" {
			continue
		}
		collapsed = append(collapsed, seg)
	}
	if len(collapsed) == 1 && collapsed[0] == "**" {
		return true
	}
	if len(collapsed) == 2 && collapsed[0] == "**" && collapsed[1] == "*" {
		return true
	}
	return false
}

// rejectWorktreePrefixedTerritoryGlob rejects .worktrees/... prefixes inside
// territory.read_globs and territory.write_globs because internal/territory
// matches those patterns against the stripped worktree-relative path.
func rejectWorktreePrefixedTerritoryGlob(field, g string) error {
	norm := strings.ToLower(strings.TrimSuffix(strings.ReplaceAll(strings.TrimSpace(g), "\\", "/"), "/"))
	if norm == ".worktrees" || strings.HasPrefix(norm, ".worktrees/") {
		return fmt.Errorf("%w: %s glob %q must be worktree-relative (omit the .worktrees/<wt>/ prefix)", ErrInvalidCharter, field, g)
	}
	return nil
}

// normalizeDenyFileTarget validates and canonicalizes a read_file/write_file
// target inside a deny rule so schema validation, permissions.json emission,
// and Go runtime enforcement share one exact representation.
func normalizeDenyFileTarget(target string) (string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", errors.New("file path target must not be empty")
	}
	if hasControlChar(trimmed) {
		return "", fmt.Errorf("file path target %q must not contain control characters or newlines", target)
	}
	if strings.ContainsAny(trimmed, "()") {
		return "", fmt.Errorf("file path target %q must not contain parentheses", target)
	}
	if trimmed == "*" {
		return "*", nil
	}
	norm := strings.ReplaceAll(trimmed, "\\", "/")
	if norm == "~" || strings.HasPrefix(norm, "~/") {
		return "", fmt.Errorf("file path target %q must not use home-directory prefix '~'", target)
	}
	if strings.HasPrefix(norm, "/") || hasWindowsDrivePrefix(norm) {
		return "", fmt.Errorf("file path target %q must be relative (not absolute)", target)
	}
	cleaned := path.Clean(norm)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" || cleaned == "." {
		return "", fmt.Errorf("file path target %q must not resolve to '.' (use '*' to deny all)", target)
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("file path target %q must not traverse above root with '..'", target)
	}
	return cleaned, nil
}

func hasWindowsDrivePrefix(s string) bool {
	return len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':'
}

// Note: regex deny patterns are matched case-sensitively (unless the pattern
// includes (?i)), whereas plain literal command denies are matched
// case-insensitively.
func parseRegexDenyTarget(target string) (pattern string, isRegex bool) {
	if len(target) >= len("regex:") && strings.EqualFold(target[:len("regex:")], "regex:") {
		return target[len("regex:"):], true
	}
	return "", false
}

// ValidateDenyPermissionRule checks that rule is a syntactically valid agy
// permissions.deny entry in action(target) form. Unlike allow rules, deny rules
// may use wildcards such as write_file(*) or command(*) because broader denials
// are strictly more restrictive.
func ValidateDenyPermissionRule(rule string) error {
	if hasControlChar(rule) {
		return fmt.Errorf("deny permission rule %q must not contain control characters or newlines", rule)
	}
	trimmed := strings.TrimSpace(rule)
	if trimmed == "" {
		return errors.New("deny permission rule must not be empty")
	}
	open := strings.IndexByte(trimmed, '(')
	if open <= 0 || !strings.HasSuffix(trimmed, ")") {
		return fmt.Errorf("deny permission rule %q must use action(target) syntax", trimmed)
	}
	action := trimmed[:open]
	if !allowedDenyPermissionActions[action] {
		return fmt.Errorf("deny permission rule %q has unsupported action %q", trimmed, action)
	}
	target := strings.TrimSpace(trimmed[open+1 : len(trimmed)-1])
	if target == "" {
		return fmt.Errorf("deny permission rule %q must have a non-empty target", trimmed)
	}
	if action == "read_file" || action == "write_file" {
		if _, err := normalizeDenyFileTarget(target); err != nil {
			return fmt.Errorf("deny permission rule %q: %w", trimmed, err)
		}
		return nil
	}
	if !hasBalancedParens(target) {
		return fmt.Errorf("deny permission rule %q has unbalanced parentheses in target", trimmed)
	}
	if action == "command" || action == "unsandboxed" {
		if pattern, isRegex := parseRegexDenyTarget(target); isRegex {
			if pattern == "" {
				return fmt.Errorf("deny permission rule %q must have a non-empty regex pattern", trimmed)
			}
			if _, err := regexp.Compile(pattern); err != nil {
				return fmt.Errorf("deny permission rule %q has invalid regex %q: %v", trimmed, pattern, err)
			}
		}
	}
	return nil
}

func checkPermissionMatchesTools(rule string, toolSet map[string]bool) error {
	open := strings.IndexByte(rule, '(')
	if open <= 0 {
		return fmt.Errorf("%w: invalid permission rule %q", ErrInvalidCharter, rule)
	}
	action := rule[:open]
	switch action {
	case "read_file":
		if !toolSet["read_file"] {
			return fmt.Errorf("%w: permissions_allow %q requires tool \"read_file\"", ErrInvalidCharter, rule)
		}
	case "write_file":
		if !toolSet["write_file"] && !toolSet["edit_file"] {
			return fmt.Errorf("%w: permissions_allow %q requires tool \"write_file\" or \"edit_file\"", ErrInvalidCharter, rule)
		}
	case "command", "unsandboxed":
		if !toolSet["run_command"] {
			return fmt.Errorf("%w: permissions_allow %q requires tool \"run_command\"", ErrInvalidCharter, rule)
		}
	case "read_url", "execute_url":
		if !toolSet["search_web"] {
			return fmt.Errorf("%w: permissions_allow %q requires tool \"search_web\"", ErrInvalidCharter, rule)
		}
	case "mcp":
		if !toolSet["call_mcp_tool"] {
			return fmt.Errorf("%w: permissions_allow %q requires tool \"call_mcp_tool\"", ErrInvalidCharter, rule)
		}
	}
	return nil
}

func validateNonEmptyTextList(field string, items []string) error {
	if len(items) == 0 {
		return fmt.Errorf("%w: %s must contain at least one entry", ErrInvalidCharter, field)
	}
	return validateOptionalTextList(field, items)
}

func validateOptionalTextList(field string, items []string) error {
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		label := fmt.Sprintf("%s[%d]", field, i)
		if err := validateSafeText(label, item, false); err != nil {
			return err
		}
		trimmed := strings.TrimSpace(item)
		if seen[trimmed] {
			return fmt.Errorf("%w: duplicate entry %q in %s", ErrInvalidCharter, trimmed, field)
		}
		seen[trimmed] = true
	}
	return nil
}

func validateSafeText(field, value string, isPersonality bool) error {
	sentinel := ErrInvalidCharter
	if isPersonality {
		sentinel = ErrInvalidPersonality
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%w: %s must not be empty", sentinel, field)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if (ch < 0x20 && ch != '\n' && ch != '\r' && ch != '\t') || ch == 0x7f {
			return fmt.Errorf("%w: %s contains disallowed control character", sentinel, field)
		}
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if atxHeadingRe.MatchString(line) {
			return fmt.Errorf("%w: %s must not contain Markdown ATX headings (%q)", sentinel, field, strings.TrimSpace(line))
		}
		if frontmatterRe.MatchString(line) {
			return fmt.Errorf("%w: %s must not contain YAML frontmatter delimiter '---'", sentinel, field)
		}
		if setextUnderlineRe.MatchString(line) {
			return fmt.Errorf("%w: %s must not contain Markdown setext heading underline (%q)", sentinel, field, strings.TrimSpace(line))
		}
		if htmlHeadingTagRe.MatchString(line) {
			return fmt.Errorf("%w: %s must not contain HTML heading tags (%q)", sentinel, field, strings.TrimSpace(line))
		}
		if codeFenceRe.MatchString(line) {
			return fmt.Errorf("%w: %s must not contain Markdown code fence delimiters", sentinel, field)
		}
	}
	return nil
}

func validateZonePath(field, target string, tRole territory.Role) error {
	norm := strings.TrimSuffix(strings.ReplaceAll(strings.TrimSpace(target), "\\", "/"), "/")
	lower := strings.ToLower(norm)
	if lower == ".office" || strings.HasPrefix(lower, ".office/") {
		if !strings.HasPrefix(lower, ".office/desks/") {
			return fmt.Errorf("%w: %s glob %q targets restricted .office zone (only own desk .office/desks/<seat>/... is allowed)", ErrInvalidCharter, field, target)
		}
		if tRole == territory.RoleContractor {
			return fmt.Errorf("%w: contractor role cannot access desk via %s %q", ErrInvalidCharter, field, target)
		}
		rest := strings.TrimPrefix(lower, ".office/desks/")
		deskSeg := strings.SplitN(rest, "/", 2)[0]
		if deskSeg == "" || strings.ContainsAny(deskSeg, "*?[]") {
			return fmt.Errorf("%w: %s glob %q must specify a concrete seat desk folder", ErrInvalidCharter, field, target)
		}
		return nil
	}
	if lower == ".worktrees" || strings.HasPrefix(lower, ".worktrees/") {
		if lower == ".worktrees" {
			return fmt.Errorf("%w: %s glob %q must specify a ticket worktree segment", ErrInvalidCharter, field, target)
		}
		rest := strings.TrimPrefix(lower, ".worktrees/")
		parts := strings.SplitN(rest, "/", 2)
		if parts[0] == "" || strings.ContainsAny(parts[0], "*?[]") || len(parts) < 2 || parts[1] == "" {
			return fmt.Errorf("%w: %s glob %q must target a path inside a specific worktree (.worktrees/<wt>/<path>)", ErrInvalidCharter, field, target)
		}
	}
	return nil
}

func validateAllowFileTarget(rule, action, target string, tRole territory.Role) error {
	if action == "write_file" && (tRole == territory.RoleQAVerifier || tRole == territory.RoleAuditor) {
		return fmt.Errorf("%w: read-only territory role %q cannot declare %q in permissions_allow", ErrInvalidCharter, tRole, rule)
	}
	if strings.HasPrefix(target, "~") {
		return fmt.Errorf("%w: permissions_allow %q cannot use home-directory prefix '~'", ErrInvalidCharter, rule)
	}
	if err := territory.ValidateGlob(target); err != nil {
		return fmt.Errorf("%w: permissions_allow %q has unsafe file target: %v", ErrInvalidCharter, rule, err)
	}
	if action == "write_file" && isBlanketGlob(target) {
		return fmt.Errorf("%w: permissions_allow %q cannot use blanket write glob", ErrInvalidCharter, rule)
	}
	if err := validateZonePath("permissions_allow", target, tRole); err != nil {
		return err
	}
	return nil
}

func isCoveredByAnyGlob(candidate string, patterns []string) bool {
	normCand := strings.ReplaceAll(strings.TrimSpace(candidate), "\\", "/")
	for _, pat := range patterns {
		normPat := strings.ReplaceAll(strings.TrimSpace(pat), "\\", "/")
		if globCovers(normPat, normCand) {
			return true
		}
	}
	return false
}

// globCovers reports whether every path matched by candidate glob cand is also
// matched by pattern glob pat (case-insensitive, slash-separated). It is
// strictly conservative: if containment cannot be proven, it returns false so
// permissions_allow can never widen access past declared territory.
func globCovers(pat, cand string) bool {
	if pat == "" || cand == "" {
		return false
	}
	pat = strings.ToLower(pat)
	cand = strings.ToLower(cand)
	if pat == cand || isRecursiveBlanketGlob(pat) {
		return true
	}
	if !strings.ContainsAny(cand, "*?[]") {
		return matchGlobCaseInsensitive(pat, cand)
	}

	pSegs := collapseDoubleStarSegments(strings.Split(pat, "/"))
	cSegs := collapseDoubleStarSegments(strings.Split(cand, "/"))

	m := len(pSegs)
	n := len(cSegs)
	prev := make([]bool, n+1)
	curr := make([]bool, n+1)
	prev[0] = true

	for i := 1; i <= m; i++ {
		pSeg := pSegs[i-1]
		isTrailingDoubleStar := pSeg == "**" && i == m

		curr[0] = false
		if pSeg == "**" && !isTrailingDoubleStar {
			curr[0] = prev[0]
		}

		for j := 1; j <= n; j++ {
			cSeg := cSegs[j-1]
			if pSeg == "**" {
				if isTrailingDoubleStar {
					// Trailing "**" in pat matches 1+ candidate segments (including "**").
					curr[j] = prev[j-1] || curr[j-1]
				} else {
					curr[j] = prev[j] || curr[j-1]
				}
				continue
			}
			if cSeg == "**" {
				// Non-"**" pattern segment can never cover recursive "**".
				curr[j] = false
				continue
			}
			curr[j] = prev[j-1] && segmentGlobCovers(pSeg, cSeg)
		}

		prev, curr = curr, prev
		for j := range curr {
			curr[j] = false
		}
	}
	return prev[n]
}

func collapseDoubleStarSegments(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg == "**" && len(out) > 0 && out[len(out)-1] == "**" {
			continue
		}
		out = append(out, seg)
	}
	return out
}

type globAtomKind uint8

const (
	atomLiteral globAtomKind = iota
	atomAnyChar
	atomStar
	atomClass
)

type globAtom struct {
	kind    globAtomKind
	ch      rune
	raw     string
	negated bool
	chars   []rune // expanded finite rune set for non-negated classes
}

// tokenizeSegmentGlob parses a single slash-free glob segment into atoms.
// Returns ok=false on malformed syntax (e.g. unclosed '[' or dangling '\').
func tokenizeSegmentGlob(s string) ([]globAtom, bool) {
	runes := []rune(s)
	atoms := make([]globAtom, 0, len(runes))
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch r {
		case '*':
			if len(atoms) > 0 && atoms[len(atoms)-1].kind == atomStar {
				continue
			}
			atoms = append(atoms, globAtom{kind: atomStar})
		case '?':
			atoms = append(atoms, globAtom{kind: atomAnyChar})
		case '\\':
			if i+1 >= len(runes) {
				return nil, false
			}
			i++
			atoms = append(atoms, globAtom{kind: atomLiteral, ch: runes[i]})
		case '[':
			start := i
			i++
			if i >= len(runes) {
				return nil, false
			}
			neg := false
			if runes[i] == '^' {
				neg = true
				i++
			}
			var chars []rune
			closed := false
			first := true
			for i < len(runes) {
				c := runes[i]
				if c == ']' && !first {
					closed = true
					break
				}
				first = false
				if c == '\\' {
					if i+1 >= len(runes) {
						return nil, false
					}
					i++
					c = runes[i]
				}
				if i+2 < len(runes) && runes[i+1] == '-' && runes[i+2] != ']' {
					hi := runes[i+2]
					if hi == '\\' {
						if i+3 >= len(runes) {
							return nil, false
						}
						hi = runes[i+3]
						i += 3
					} else {
						i += 2
					}
					if hi < c || hi-c > 256 {
						// Too large or invalid range: keep conservative.
						return nil, false
					}
					for rr := c; rr <= hi; rr++ {
						chars = append(chars, rr)
					}
				} else {
					chars = append(chars, c)
				}
				i++
			}
			if !closed {
				return nil, false
			}
			atoms = append(atoms, globAtom{
				kind:    atomClass,
				raw:     string(runes[start : i+1]),
				negated: neg,
				chars:   chars,
			})
		default:
			atoms = append(atoms, globAtom{kind: atomLiteral, ch: r})
		}
	}
	return atoms, true
}

func (a globAtom) matchesRune(r rune) bool {
	switch a.kind {
	case atomLiteral:
		return a.ch == r
	case atomAnyChar:
		return true
	case atomClass:
		for _, c := range a.chars {
			if c == r {
				return !a.negated
			}
		}
		return a.negated
	default:
		return false
	}
}

// segmentGlobCovers reports whether every segment string matched by cSeg is
// also matched by pSeg (both already lowercased, slash-free).
func segmentGlobCovers(pSeg, cSeg string) bool {
	if pSeg == cSeg || pSeg == "*" {
		return true
	}
	if !strings.ContainsAny(cSeg, "*?[]") {
		matched, err := path.Match(pSeg, cSeg)
		return err == nil && matched
	}
	pAtoms, ok := tokenizeSegmentGlob(pSeg)
	if !ok {
		return false
	}
	cAtoms, ok := tokenizeSegmentGlob(cSeg)
	if !ok {
		return false
	}
	memo := make(map[[2]int]bool)
	var covers func(pi, ci int) bool
	covers = func(pi, ci int) bool {
		key := [2]int{pi, ci}
		if v, seen := memo[key]; seen {
			return v
		}
		var res bool
		switch {
		case pi == len(pAtoms) && ci == len(cAtoms):
			res = true
		case pi == len(pAtoms):
			res = false
		case pAtoms[pi].kind == atomStar:
			// "*" can match zero candidate atoms or consume one candidate atom.
			res = covers(pi+1, ci) || (ci < len(cAtoms) && covers(pi, ci+1))
		case ci == len(cAtoms):
			res = false
		default:
			pa := pAtoms[pi]
			ca := cAtoms[ci]
			switch ca.kind {
			case atomStar:
				// Candidate "*" can only be covered by pattern "*" (handled above).
				res = false
			case atomAnyChar:
				if pa.kind == atomAnyChar {
					res = covers(pi+1, ci+1)
				}
			case atomLiteral:
				if pa.matchesRune(ca.ch) {
					res = covers(pi+1, ci+1)
				}
			case atomClass:
				if ca.negated {
					// Negated class in candidate matches arbitrary runes; only "*" covers it safely.
					res = false
				} else {
					allMatch := len(ca.chars) > 0
					for _, r := range ca.chars {
						if !pa.matchesRune(r) {
							allMatch = false
							break
						}
					}
					if allMatch {
						res = covers(pi+1, ci+1)
					}
				}
			}
		}
		memo[key] = res
		return res
	}
	return covers(0, 0)
}

func findCoveringForbiddenGlob(candidate string, forbidden []string) (string, bool) {
	normCand := strings.ReplaceAll(strings.TrimSpace(candidate), "\\", "/")
	candidates := []string{normCand}
	if sub, ok := stripZonePrefix(normCand); ok {
		candidates = append(candidates, sub)
	}
	for _, fg := range forbidden {
		normFG := strings.ReplaceAll(strings.TrimSpace(fg), "\\", "/")
		for _, cand := range candidates {
			if strings.EqualFold(normFG, cand) || matchGlobCaseInsensitive(normFG, cand) {
				return fg, true
			}
		}
	}
	return "", false
}

// matchGlobCaseInsensitive matches slash-separated relative globs identically to
// territory.MatchGlob, always folding ASCII/Unicode case so macOS and Windows
// case-insensitive filesystems cannot be bypassed at charter validation time.
func matchGlobCaseInsensitive(pattern, target string) bool {
	if pattern == "" || target == "" {
		return false
	}
	pattern = strings.ToLower(pattern)
	target = strings.ToLower(target)

	rawPat := strings.Split(pattern, "/")
	pat := make([]string, 0, len(rawPat))
	for _, seg := range rawPat {
		if seg == "**" && len(pat) > 0 && pat[len(pat)-1] == "**" {
			continue
		}
		pat = append(pat, seg)
	}
	tgt := strings.Split(target, "/")

	m := len(pat)
	n := len(tgt)
	prev := make([]bool, n+1)
	curr := make([]bool, n+1)
	prev[0] = true

	for i := 1; i <= m; i++ {
		pSeg := pat[i-1]
		isTrailingDoubleStar := pSeg == "**" && i == m

		curr[0] = false
		if pSeg == "**" && !isTrailingDoubleStar {
			curr[0] = prev[0]
		}

		for j := 1; j <= n; j++ {
			if pSeg == "**" {
				if isTrailingDoubleStar {
					curr[j] = prev[j-1] || curr[j-1]
				} else {
					curr[j] = prev[j] || curr[j-1]
				}
				continue
			}
			matched, err := path.Match(pSeg, tgt[j-1])
			curr[j] = err == nil && matched && prev[j-1]
		}

		prev, curr = curr, prev
		for j := range curr {
			curr[j] = false
		}
	}

	return prev[n]
}

func splitPermissionRule(rule string) (action, target string, ok bool) {
	open := strings.IndexByte(rule, '(')
	if open <= 0 || !strings.HasSuffix(rule, ")") {
		return "", "", false
	}
	return rule[:open], strings.TrimSpace(rule[open+1 : len(rule)-1]), true
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasBalancedParens(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

// parseStrictYAMLMapping parses exactly one YAML mapping document and checks
// recursively for duplicate mapping keys.
func parseStrictYAMLMapping(data []byte, sentinel error) (*yaml.Node, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty YAML document", sentinel)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: invalid YAML: %v", sentinel, err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: multiple YAML documents are not allowed", sentinel)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: root YAML value must be a mapping", sentinel)
	}
	root := doc.Content[0]
	if err := checkNoDuplicateYAMLKeys(root, sentinel); err != nil {
		return nil, err
	}
	return root, nil
}

func checkNoDuplicateYAMLKeys(node *yaml.Node, sentinel error) error {
	if node == nil {
		return nil
	}
	switch node.Kind {
	case yaml.MappingNode:
		seen := make(map[string]bool, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i].Value
			if seen[k] {
				return fmt.Errorf("%w: duplicate YAML key %q", sentinel, k)
			}
			seen[k] = true
			if err := checkNoDuplicateYAMLKeys(node.Content[i+1], sentinel); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if err := checkNoDuplicateYAMLKeys(item, sentinel); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkRequiredMappingKeys(mapping *yaml.Node, prefix string, required []string, sentinel error) (map[string]*yaml.Node, error) {
	present := make(map[string]*yaml.Node, len(mapping.Content)/2)
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		present[mapping.Content[i].Value] = mapping.Content[i+1]
	}
	for _, key := range required {
		val, ok := present[key]
		if !ok || val == nil || val.Tag == "!!null" {
			return nil, fmt.Errorf("%w: missing required field %q", sentinel, prefix+key)
		}
	}
	return present, nil
}
