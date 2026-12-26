package config

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

const (
	// DefaultWorkerRole is the default agy agent name for implementation workers.
	// Antigravity agent definition files live in CO-012 (#12).
	DefaultWorkerRole = "krew-lead"
	// DefaultWorkerModel is the default agy model slug for implementation workers.
	DefaultWorkerModel = "gemini-4-neon-medium"
	// DefaultWorkerEffort is the default agy reasoning effort for implementation workers.
	DefaultWorkerEffort = "medium"
)

// WorkerConfig holds default agy settings for spawned workers and optional
// per-role seat overrides. Setting permissions_allow replaces (does not merge
// with) the built-in worktree and command defaults; only read_file for
// KAIRON_INPUT_DOCUMENT is always added at spawn time.
type WorkerConfig struct {
	Role                       string                      `yaml:"role"`
	Model                      string                      `yaml:"model"`
	Effort                     string                      `yaml:"effort"`
	PermissionsAllow           []string                    `yaml:"permissions_allow"`
	DangerouslySkipPermissions bool                        `yaml:"dangerously_skip_permissions"`
	Seats                      map[string]WorkerSeatConfig `yaml:"seats"`
}

// WorkerSeatConfig configures one worker role's agy model, reasoning effort,
// and scoped permissions.allow rules. When non-empty, PermissionsAllow
// replaces worker.permissions_allow and the built-in defaults rather than
// merging with them.
type WorkerSeatConfig struct {
	Model            string   `yaml:"model"`
	Effort           string   `yaml:"effort"`
	PermissionsAllow []string `yaml:"permissions_allow"`
}

// allowedPermissionActions lists the action names supported by agy's
// permissions.allow rule syntax: action(target).
var allowedPermissionActions = map[string]bool{
	"read_file":   true,
	"write_file":  true,
	"command":     true,
	"unsandboxed": true,
	"read_url":    true,
	"execute_url": true,
	"mcp":         true,
}

var blockedUnsandboxedBinaries = map[string]bool{
	"sh":             true,
	"bash":           true,
	"dash":           true,
	"zsh":            true,
	"fish":           true,
	"ksh":            true,
	"csh":            true,
	"tcsh":           true,
	"cmd":            true,
	"cmd.exe":        true,
	"powershell":     true,
	"powershell.exe": true,
	"pwsh":           true,
	"pwsh.exe":       true,
	"sudo":           true,
	"su":             true,
	"env":            true,
	"eval":           true,
	"exec":           true,
	"xargs":          true,
}

var regexBypassProbes = []string{
	"",
	"rm",
	"rm -rf /",
	"sudo",
	"sudo id",
	"sh",
	"/bin/sh",
	"curl http://example.com",
	"chmod 777 /",
	"env",
}

// EffectiveWorkerRole returns the configured worker role, or DefaultWorkerRole
// when unset.
func (c *Config) EffectiveWorkerRole() string {
	if c != nil {
		if role := strings.TrimSpace(c.Worker.Role); role != "" {
			return role
		}
	}
	return DefaultWorkerRole
}

// EffectiveWorkerSeat resolves the effective model, effort, and permissions.allow
// rules for role by layering seat overrides over worker defaults and built-in
// defaults. Non-empty PermissionsAllow lists replace lower layers instead of
// merging with them. The returned slice is freshly allocated.
func (c *Config) EffectiveWorkerSeat(role string) WorkerSeatConfig {
	out := WorkerSeatConfig{
		Model:  DefaultWorkerModel,
		Effort: DefaultWorkerEffort,
	}
	if c == nil {
		return out
	}
	role = strings.TrimSpace(role)
	if role == "" {
		role = c.EffectiveWorkerRole()
	}
	if m := strings.TrimSpace(c.Worker.Model); m != "" {
		out.Model = m
	}
	if e := strings.TrimSpace(c.Worker.Effort); e != "" {
		out.Effort = e
	}
	if len(c.Worker.PermissionsAllow) > 0 {
		out.PermissionsAllow = cloneTrimmed(c.Worker.PermissionsAllow)
	}
	if seat, ok := c.Worker.Seats[role]; ok {
		if m := strings.TrimSpace(seat.Model); m != "" {
			out.Model = m
		}
		if e := strings.TrimSpace(seat.Effort); e != "" {
			out.Effort = e
		}
		if len(seat.PermissionsAllow) > 0 {
			out.PermissionsAllow = cloneTrimmed(seat.PermissionsAllow)
		}
	}
	return out
}

func cloneTrimmed(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

// ValidatePermissionRule checks that rule is a scoped agy permissions.allow
// entry in action(target) form. Control characters, malformed parentheses,
// root/home path grants, unbounded regexes, bare unsandboxed shells, and
// blanket wildcards like "*", "**", or "*/*" are rejected.
func ValidatePermissionRule(rule string) error {
	if hasControlChar(rule) {
		return fmt.Errorf("permission rule %q must not contain control characters or newlines", rule)
	}
	trimmed := strings.TrimSpace(rule)
	if trimmed == "" {
		return fmt.Errorf("permission rule must not be empty")
	}
	if trimmed == "*" || strings.HasPrefix(trimmed, "--") {
		return fmt.Errorf("permission rule %q is not allowed; use scoped action(target) rules", trimmed)
	}
	open := strings.IndexByte(trimmed, '(')
	if open <= 0 || !strings.HasSuffix(trimmed, ")") {
		return fmt.Errorf("permission rule %q must use action(target) syntax", trimmed)
	}
	action := trimmed[:open]
	if !allowedPermissionActions[action] {
		return fmt.Errorf("permission rule %q has unsupported action %q", trimmed, action)
	}
	target := strings.TrimSpace(trimmed[open+1 : len(trimmed)-1])
	if target == "" {
		return fmt.Errorf("permission rule %q must have a non-empty target", trimmed)
	}
	if action == "read_file" || action == "write_file" {
		if strings.ContainsAny(target, "()") {
			return fmt.Errorf("permission rule %q must not contain parentheses in file path target", trimmed)
		}
		if isOverbroadPathTarget(action, target) {
			return fmt.Errorf("permission rule %q grants overly broad filesystem access", trimmed)
		}
		return nil
	}
	if !hasBalancedParens(target) {
		return fmt.Errorf("permission rule %q has unbalanced parentheses in target", trimmed)
	}
	if isWildcardOnlyTarget(target) {
		return fmt.Errorf("permission rule %q uses a blanket wildcard; scope the target explicitly", trimmed)
	}
	if (action == "command" || action == "unsandboxed") && strings.HasPrefix(target, "regex:") {
		if err := validateRegexTarget(trimmed, strings.TrimPrefix(target, "regex:")); err != nil {
			return err
		}
	}
	if action == "unsandboxed" && !strings.HasPrefix(target, "regex:") {
		fields := strings.Fields(target)
		if len(fields) == 0 {
			return fmt.Errorf("permission rule %q must have a non-empty target", trimmed)
		}
		base := strings.ToLower(path.Base(strings.ReplaceAll(fields[0], "\\", "/")))
		if blockedUnsandboxedBinaries[base] {
			return fmt.Errorf("permission rule %q allows unrestricted shell or escalation binary %q unsandboxed", trimmed, base)
		}
	}
	return nil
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

func isWildcardOnlyTarget(target string) bool {
	hasWildcard := false
	for _, r := range target {
		switch r {
		case '*':
			hasWildcard = true
		case '/', '\\', '.', ' ', '\t':
		default:
			return false
		}
	}
	return hasWildcard
}

func isOverbroadPathTarget(action, target string) bool {
	norm := strings.ReplaceAll(target, "\\", "/")
	if len(norm) >= 2 && ((norm[0] >= 'a' && norm[0] <= 'z') || (norm[0] >= 'A' && norm[0] <= 'Z')) && norm[1] == ':' {
		norm = norm[2:]
	}
	if norm == "." && action == "read_file" {
		return false
	}
	if strings.HasPrefix(norm, "~") {
		rest := strings.TrimLeft(norm[1:], "/")
		if rest == "" || isWildcardOnlyTarget(rest) {
			return true
		}
	}
	cleaned := strings.Trim(norm, "/")
	if cleaned == "" {
		return true
	}
	return isWildcardOnlyTarget(cleaned)
}

func validateRegexTarget(rule, pat string) error {
	if strings.TrimSpace(pat) == "" {
		return fmt.Errorf("permission rule %q must have a non-empty regex pattern", rule)
	}
	re, err := regexp.Compile("^(?:" + pat + ")$")
	if err != nil {
		return fmt.Errorf("permission rule %q has invalid regex pattern: %w", rule, err)
	}
	for _, probe := range regexBypassProbes {
		if re.MatchString(probe) {
			return fmt.Errorf("permission rule %q regex is overly broad (matches %q)", rule, probe)
		}
	}
	return nil
}

// Validate checks worker configuration and permission rules in config.yaml.
func (w *WorkerConfig) Validate() error {
	if w.DangerouslySkipPermissions {
		return fmt.Errorf("worker.dangerously_skip_permissions is not allowed in config.yaml; use scoped permissions_allow rules")
	}
	for _, rule := range w.PermissionsAllow {
		if err := ValidatePermissionRule(rule); err != nil {
			return fmt.Errorf("worker.permissions_allow: %w", err)
		}
	}
	roles := make([]string, 0, len(w.Seats))
	for role := range w.Seats {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	for _, role := range roles {
		seat := w.Seats[role]
		for _, rule := range seat.PermissionsAllow {
			if err := ValidatePermissionRule(rule); err != nil {
				return fmt.Errorf("worker.seats[%q].permissions_allow: %w", role, err)
			}
		}
	}
	return nil
}
