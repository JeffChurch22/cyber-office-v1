package config

import (
	"fmt"
	"sort"
	"strings"
)

const (
	// DefaultWorkerRole is the default agy agent name for implementation workers.
	DefaultWorkerRole = "krew-lead"
	// DefaultWorkerModel is the default agy model slug for implementation workers.
	DefaultWorkerModel = "gemini-4-neon"
	// DefaultWorkerEffort is the default agy reasoning effort for implementation workers.
	DefaultWorkerEffort = "medium"
)

// WorkerConfig holds default agy settings for spawned workers and optional
// per-role seat overrides.
type WorkerConfig struct {
	Role                       string                      `yaml:"role"`
	Model                      string                      `yaml:"model"`
	Effort                     string                      `yaml:"effort"`
	PermissionsAllow           []string                    `yaml:"permissions_allow"`
	DangerouslySkipPermissions bool                        `yaml:"dangerously_skip_permissions"`
	Seats                      map[string]WorkerSeatConfig `yaml:"seats"`
}

// WorkerSeatConfig configures one worker role's agy model, reasoning effort,
// and scoped permissions.allow rules.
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
// defaults. The returned slice is freshly allocated.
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
// entry in action(target) form. Blanket wildcards like "*" or "command(*)" and
// CLI bypass flags are rejected so workers never receive unrestricted access.
func ValidatePermissionRule(rule string) error {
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
	if target == "*" {
		return fmt.Errorf("permission rule %q uses a blanket wildcard; scope the target explicitly", trimmed)
	}
	return nil
}

// Validate checks worker permission rules in config.yaml.
func (w *WorkerConfig) Validate() error {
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
