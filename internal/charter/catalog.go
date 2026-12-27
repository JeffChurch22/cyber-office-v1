package charter

import (
	"sort"
	"strings"

	"github.com/jbrinkman/kairon/internal/territory"
)

// MaxSubagentDepth caps delegation depth across Cyber Office (Boss -> Lead -> Staff/Helper).
const MaxSubagentDepth = 3

// validAntigravityTools is the authoritative allowlist of active Antigravity
// built-in tool names (retired legacy names such as view_file, write_to_file,
// replace_file_content, and Kiro names such as read, write, shell are rejected).
var validAntigravityTools = map[string]bool{
	// File and directory operations
	"read_file":  true,
	"write_file": true,
	"edit_file":  true,
	// Search and research
	"search_web": true,
	// System and execution
	"run_command":    true,
	"manage_task":    true,
	"schedule":       true,
	"call_mcp_tool":  true,
	"list_resources": true,
	"read_resource":  true,
	// Agent collaboration
	"invoke_subagent":  true,
	"define_subagent":  true,
	"send_message":     true,
	"manage_subagents": true,
	// Interaction and media
	"ask_question":   true,
	"generate_image": true,
}

var subagentControlTools = map[string]bool{
	"invoke_subagent":  true,
	"define_subagent":  true,
	"manage_subagents": true,
}

type agyModelInfo struct {
	frontmatterTier string // "pro" or "flash" for .agents/agents/<role>/agent.md frontmatter
	effortSuffix    string // "" when slug does not encode an effort level
}

// validAgyModels lists exact Antigravity CLI (`agy models`) slugs plus
// shadow/helper flash-lite slugs configured in internal/inference/pricing.go.
var validAgyModels = map[string]agyModelInfo{
	"gemini-4-carbon-low":          {frontmatterTier: "pro", effortSuffix: "low"},
	"gemini-4-carbon-medium":       {frontmatterTier: "pro", effortSuffix: "medium"},
	"gemini-4-carbon-high":         {frontmatterTier: "pro", effortSuffix: "high"},
	"gemini-4-neon-low":            {frontmatterTier: "pro", effortSuffix: "low"},
	"gemini-4-neon-medium":         {frontmatterTier: "pro", effortSuffix: "medium"},
	"gemini-4-neon-high":           {frontmatterTier: "pro", effortSuffix: "high"},
	"gemini-4-neon-xhigh":          {frontmatterTier: "pro", effortSuffix: "xhigh"},
	"gemini-4-hydrogen-low":        {frontmatterTier: "flash", effortSuffix: "low"},
	"gemini-4-hydrogen-medium":     {frontmatterTier: "flash", effortSuffix: "medium"},
	"gemini-4-hydrogen-high":       {frontmatterTier: "flash", effortSuffix: "high"},
	"gemini-4-hydrogen-xhigh":      {frontmatterTier: "flash", effortSuffix: "xhigh"},
	"gemini-helium-low":            {frontmatterTier: "flash", effortSuffix: "low"},
	"gemini-helium-medium":         {frontmatterTier: "flash", effortSuffix: "medium"},
	"gemini-helium-high":           {frontmatterTier: "flash", effortSuffix: "high"},
	"gemini-helium-xhigh":          {frontmatterTier: "flash", effortSuffix: "xhigh"},
	"gemini-pro-orchestrator":      {frontmatterTier: "pro"},
	"gemini-pro-orchestrator-neon": {frontmatterTier: "pro"},
	"gemini-3.5-flash-lite":        {frontmatterTier: "flash"},
	"gemini-2.5-flash-lite":        {frontmatterTier: "flash"},
	"claude-opus-5-5-low":          {frontmatterTier: "pro", effortSuffix: "low"},
	"claude-opus-5-5-medium":       {frontmatterTier: "pro", effortSuffix: "medium"},
	"claude-opus-5-5-high":         {frontmatterTier: "pro", effortSuffix: "high"},
	"claude-sonnet-5-5-low":        {frontmatterTier: "pro", effortSuffix: "low"},
	"claude-sonnet-5-5-medium":     {frontmatterTier: "pro", effortSuffix: "medium"},
	"claude-sonnet-5-5-high":       {frontmatterTier: "pro", effortSuffix: "high"},
}

// validAgyEfforts matches `agy --effort` accepted values.
var validAgyEfforts = map[string]bool{
	"none":   true,
	"low":    true,
	"medium": true,
	"high":   true,
	"xhigh":  true,
	"max":    true,
}

// allowedDenyPermissionActions mirrors agy's permissions.deny action names.
var allowedDenyPermissionActions = map[string]bool{
	"read_file":   true,
	"write_file":  true,
	"command":     true,
	"unsandboxed": true,
	"read_url":    true,
	"execute_url": true,
	"mcp":         true,
}

// IsValidTool reports whether name is an exact Antigravity built-in tool name.
func IsValidTool(name string) bool {
	return validAntigravityTools[name]
}

// ValidTools returns a sorted copy of all valid Antigravity built-in tool names.
func ValidTools() []string {
	out := make([]string, 0, len(validAntigravityTools))
	for k := range validAntigravityTools {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsValidModel reports whether slug is a known Antigravity CLI (`agy`) model slug.
func IsValidModel(slug string) bool {
	_, ok := validAgyModels[slug]
	return ok
}

// ValidModels returns a sorted copy of all valid Antigravity CLI model slugs.
func ValidModels() []string {
	out := make([]string, 0, len(validAgyModels))
	for k := range validAgyModels {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ModelFrontmatterTier returns the Antigravity agent.md frontmatter tier
// ("pro" or "flash") for a valid agy model slug.
func ModelFrontmatterTier(slug string) (string, bool) {
	info, ok := validAgyModels[slug]
	if !ok {
		return "", false
	}
	return info.frontmatterTier, true
}

// IsValidEffort reports whether effort is accepted by `agy --effort`.
func IsValidEffort(effort string) bool {
	return validAgyEfforts[effort]
}

// deriveTerritoryRole infers a three-way territory.Role from standard Cyber
// Office charter role names when territory.role is omitted.
func deriveTerritoryRole(role string) (territory.Role, bool) {
	switch role {
	case "ceo":
		return territory.RoleCEO, true
	case "boss":
		return territory.RoleBoss, true
	case "architect":
		return territory.RoleArchitect, true
	case "qa-verifier", "qa":
		return territory.RoleQAVerifier, true
	case "contractor":
		return territory.RoleContractor, true
	case "auditor":
		return territory.RoleAuditor, true
	case "staff":
		return territory.RoleStaff, true
	}
	switch {
	case strings.HasSuffix(role, "-lead"):
		return territory.RoleLead, true
	case strings.HasPrefix(role, "staff-"):
		return territory.RoleStaff, true
	case strings.HasSuffix(role, "-auditor"):
		return territory.RoleAuditor, true
	case strings.HasPrefix(role, "contractor-"):
		return territory.RoleContractor, true
	}
	return "", false
}
