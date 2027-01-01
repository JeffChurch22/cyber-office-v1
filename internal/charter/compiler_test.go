package charter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jbrinkman/kairon/internal/config"
	"github.com/jbrinkman/kairon/internal/eval"
	"github.com/jbrinkman/kairon/internal/territory"
)

func TestCompileCharterOutputsAgentPermissionsAndTerritory(t *testing.T) {
	ws := t.TempDir()
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatalf("ParseCharter: %v", err)
	}
	// Add a forbidden_glob only on a forbidden rule to prove compiler merges it into territory.Policy.
	c.Forbidden = append(c.Forbidden, ForbiddenRule{
		ID:             "no-secrets",
		Description:    "Never read or modify secret key files.",
		ForbiddenGlobs: []string{"**/*.pem"},
	})

	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: ws,
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	if compiled.AgentRelPath != ".agents/agents/backend-lead/agent.md" {
		t.Errorf("AgentRelPath = %q, want .agents/agents/backend-lead/agent.md", compiled.AgentRelPath)
	}
	if compiled.PermissionsRelPath != ".agents/agents/backend-lead/permissions.json" {
		t.Errorf("PermissionsRelPath = %q, want .agents/agents/backend-lead/permissions.json", compiled.PermissionsRelPath)
	}

	// Verify RTCC headings using internal/eval/audit.go's exact check.
	if problems := eval.CheckRTCC(compiled.AgentMarkdown); len(problems) > 0 {
		t.Fatalf("compiled agent.md failed eval.CheckRTCC: %v\n---\n%s", problems, compiled.AgentMarkdown)
	}

	// Verify YAML frontmatter.
	fm, body := splitFrontmatter(t, compiled.AgentMarkdown)
	if fm.Name != "backend-lead" {
		t.Errorf("frontmatter.name = %q, want backend-lead", fm.Name)
	}
	if fm.Description != c.Mission {
		t.Errorf("frontmatter.description = %q, want %q", fm.Description, c.Mission)
	}
	wantTools := []string{"edit_file", "invoke_subagent", "read_file", "run_command", "send_message", "write_file"}
	if !reflect.DeepEqual(fm.Tools, wantTools) {
		t.Errorf("frontmatter.tools = %v, want %v", fm.Tools, wantTools)
	}
	if !fm.ExcludeDefaultComponents {
		t.Errorf("frontmatter.excludeDefaultComponents = false, want true")
	}
	if !fm.MainAgent || !fm.Subagent {
		t.Errorf("frontmatter mainAgent=%v subagent=%v, want both true", fm.MainAgent, fm.Subagent)
	}
	if fm.Model != "pro" {
		t.Errorf("frontmatter.model = %q, want pro", fm.Model)
	}
	if fm.CommandExecutionPolicy != "sandbox" {
		t.Errorf("frontmatter.commandExecutionPolicy = %q, want sandbox", fm.CommandExecutionPolicy)
	}
	if problems := eval.CheckRTCC(body); len(problems) > 0 {
		t.Fatalf("markdown body failed eval.CheckRTCC: %v", problems)
	}

	// Verify permissions.json structure and rules.
	var permDoc PermissionsDocument
	if err := json.Unmarshal(compiled.PermissionsJSON, &permDoc); err != nil {
		t.Fatalf("unmarshal PermissionsJSON: %v", err)
	}
	if permDoc.AgentMode != "" {
		t.Errorf("agentMode = %q, want empty", permDoc.AgentMode)
	}
	if permDoc.ToolPermission != "request-review" {
		t.Errorf("toolPermission = %q, want request-review", permDoc.ToolPermission)
	}
	if permDoc.AllowNonWorkspaceAccess {
		t.Errorf("allowNonWorkspaceAccess = true, want false")
	}
	for _, allowRule := range permDoc.Permissions.Allow {
		if err := config.ValidatePermissionRule(allowRule); err != nil {
			t.Errorf("emitted allow rule %q failed ValidatePermissionRule: %v", allowRule, err)
		}
	}
	for _, wantAllow := range []string{
		"read_file(.office/desks/backend-lead/**)",
		"read_file(.worktrees/CO-012/**)",
		"write_file(.office/desks/backend-lead/**)",
		"write_file(.worktrees/CO-012/cmd/**)",
		"write_file(.worktrees/CO-012/internal/**)",
		"write_file(.worktrees/CO-012/go.mod)",
		"write_file(.worktrees/CO-012/go.sum)",
		"command(go test)",
		"command(go vet)",
		"command(git status)",
	} {
		if !slices.Contains(permDoc.Permissions.Allow, wantAllow) {
			t.Errorf("permissions.allow %v missing %q", permDoc.Permissions.Allow, wantAllow)
		}
	}
	for _, wantDeny := range []string{
		"command(git merge)",
		"command(gh pr merge)",
		"read_file(web/**)",
		"read_file(.worktrees/CO-012/web/**)",
		"read_file(.office/desks/backend-lead/web/**)",
		"write_file(web/**)",
		"write_file(.worktrees/CO-012/web/**)",
		"write_file(.office/desks/backend-lead/web/**)",
		"read_file(tests/**)",
		"read_file(.worktrees/CO-012/tests/**)",
		"read_file(.office/desks/backend-lead/tests/**)",
		"write_file(tests/**)",
		"write_file(.worktrees/CO-012/tests/**)",
		"write_file(.office/desks/backend-lead/tests/**)",
		"read_file(charters/**)",
		"read_file(.worktrees/CO-012/charters/**)",
		"read_file(.office/desks/backend-lead/charters/**)",
		"write_file(charters/**)",
		"write_file(.worktrees/CO-012/charters/**)",
		"write_file(.office/desks/backend-lead/charters/**)",
		"read_file(**/*.pem)",
		"read_file(.worktrees/CO-012/**/*.pem)",
		"read_file(.office/desks/backend-lead/**/*.pem)",
		"write_file(**/*.pem)",
		"write_file(.worktrees/CO-012/**/*.pem)",
		"write_file(.office/desks/backend-lead/**/*.pem)",
		"read_url(*)",
		"execute_url(*)",
		"mcp(*)",
	} {
		if !slices.Contains(permDoc.Permissions.Deny, wantDeny) {
			t.Errorf("permissions.deny %v missing %q", permDoc.Permissions.Deny, wantDeny)
		}
	}
	// Verify CompiledCharter exposes denied_permissions (EXT-CO012-003).
	for _, wantDP := range []string{"command(git merge)", "command(gh pr merge)"} {
		if !slices.Contains(compiled.DeniedPermissions, wantDP) {
			t.Errorf("compiled.DeniedPermissions %v missing %q", compiled.DeniedPermissions, wantDP)
		}
	}

	// Verify territory.Policy includes merged forbidden globs and constructs a working PathAuthorizer.
	if compiled.TerritoryPolicy.SeatID != "backend-lead" || compiled.TerritoryPolicy.Role != territory.RoleLead {
		t.Errorf("TerritoryPolicy seat/role = %q/%q, want backend-lead/lead", compiled.TerritoryPolicy.SeatID, compiled.TerritoryPolicy.Role)
	}
	if !slices.Contains(compiled.TerritoryPolicy.ForbiddenGlobs, "**/*.pem") {
		t.Errorf("TerritoryPolicy.ForbiddenGlobs %v missing **/*.pem merged from forbidden[]", compiled.TerritoryPolicy.ForbiddenGlobs)
	}
	if _, err := territory.NewPathAuthorizer(compiled.TerritoryPolicy); err != nil {
		t.Fatalf("territory.NewPathAuthorizer(compiled.TerritoryPolicy): %v", err)
	}
}

func TestCompileReadOnlyRoleDisablesWriteAndShell(t *testing.T) {
	raw := `role: fresh-eyes-auditor
mission: Perform blind independent quality audits without prior report bias.
authority:
  - Inspect git history, code, test results, and desk logs read-only.
tools:
  - read_file
territory:
  role: auditor
  department: charters-audit
  read_globs:
    - "**"
  write_globs: []
  forbidden_globs:
    - "**/*.pem"
subagents:
  allowed: false
  max_depth: 0
  down_tier_models: []
model:
  agy_slug: gemini-4-hydrogen-medium
  effort: medium
budget:
  max_usd_per_ticket: 2.0
  knock_budget: 0
escalation:
  - Deliver blind audit report directly to CEO without Boss filtering.
forbidden:
  - id: no-writes-or-shell
    description: Never modify files or execute shell commands.
    forbid_tools:
      - write_file
      - edit_file
      - run_command
    deny_actions:
      - "charter.edit"
      - "succession.run"
audit_metrics:
  - dissent_preservation_rate
`
	c, err := ParseCharter([]byte(raw))
	if err != nil {
		t.Fatalf("ParseCharter: %v", err)
	}
	compiled, err := Compile(c, CompileOptions{})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	fm, _ := splitFrontmatter(t, compiled.AgentMarkdown)
	if fm.CommandExecutionPolicy != "off" {
		t.Errorf("commandExecutionPolicy = %q, want off", fm.CommandExecutionPolicy)
	}
	if fm.Model != "flash" {
		t.Errorf("frontmatter.model = %q, want flash", fm.Model)
	}
	for _, wantDeny := range []string{"write_file(*)", "command(*)", "unsandboxed(*)"} {
		if !slices.Contains(compiled.Permissions.Permissions.Deny, wantDeny) {
			t.Errorf("permissions.deny %v missing %q", compiled.Permissions.Permissions.Deny, wantDeny)
		}
	}
	if problems := eval.CheckRTCC(compiled.AgentMarkdown); len(problems) > 0 {
		t.Fatalf("CheckRTCC failed: %v", problems)
	}
}

func TestCompileIsDeterministicAcrossRepeatedRunsAndInputOrdering(t *testing.T) {
	c1, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	// Reverse order-independent lists on c2.
	slices.Reverse(c2.Tools)
	slices.Reverse(c2.PermissionsAllow)
	slices.Reverse(c2.Territory.WriteGlobs)
	slices.Reverse(c2.Territory.ForbiddenGlobs)

	out1, err := Compile(c1, CompileOptions{})
	if err != nil {
		t.Fatalf("Compile(c1): %v", err)
	}
	out2, err := Compile(c2, CompileOptions{})
	if err != nil {
		t.Fatalf("Compile(c2): %v", err)
	}
	if out1.AgentMarkdown != out2.AgentMarkdown {
		t.Errorf("AgentMarkdown not deterministic across reordered lists")
	}
	if !bytes.Equal(out1.PermissionsJSON, out2.PermissionsJSON) {
		t.Errorf("PermissionsJSON not deterministic:\n%s\nvs\n%s", out1.PermissionsJSON, out2.PermissionsJSON)
	}
	if !reflect.DeepEqual(out1.TerritoryPolicy, out2.TerritoryPolicy) {
		t.Errorf("TerritoryPolicy not deterministic:\n%+v\nvs\n%+v", out1.TerritoryPolicy, out2.TerritoryPolicy)
	}
}

func TestBuildPermissionsSkipsDeskAllowWhenDesksForbiddenAndValidatesAllDenyRules(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c.Territory.ForbiddenGlobs = append(c.Territory.ForbiddenGlobs, ".office/desks/**")

	doc, _, err := BuildPermissions(c)
	if err != nil {
		t.Fatalf("BuildPermissions: %v", err)
	}
	deskAllow := "write_file(.office/desks/backend-lead/**)"
	if slices.Contains(doc.Permissions.Allow, deskAllow) {
		t.Errorf("permissions.allow %v should not contain %q when .office/desks/** is forbidden", doc.Permissions.Allow, deskAllow)
	}
	if !slices.Contains(doc.Permissions.Deny, "write_file(.office/desks/**)") {
		t.Errorf("permissions.deny %v missing write_file(.office/desks/**)", doc.Permissions.Deny)
	}
	for _, d := range doc.Permissions.Deny {
		if err := ValidateDenyPermissionRule(d); err != nil {
			t.Errorf("emitted deny rule %q failed ValidateDenyPermissionRule: %v", d, err)
		}
	}
}

func TestWriteCompiledWritesAgentAndPermissionsFiles(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := Compile(c, CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	outRoot := t.TempDir()
	agentPath, permPath, err := WriteCompiled(outRoot, compiled)
	if err != nil {
		t.Fatalf("WriteCompiled: %v", err)
	}

	wantAgent := filepath.Join(outRoot, ".agents", "agents", "backend-lead", "agent.md")
	wantPerm := filepath.Join(outRoot, ".agents", "agents", "backend-lead", "permissions.json")
	if agentPath != wantAgent || permPath != wantPerm {
		t.Fatalf("paths = (%q, %q), want (%q, %q)", agentPath, permPath, wantAgent, wantPerm)
	}

	gotAgent, err := os.ReadFile(agentPath)
	if err != nil {
		t.Fatalf("read agent.md: %v", err)
	}
	if string(gotAgent) != compiled.AgentMarkdown {
		t.Errorf("disk agent.md does not match compiled.AgentMarkdown")
	}
	gotPerm, err := os.ReadFile(permPath)
	if err != nil {
		t.Fatalf("read permissions.json: %v", err)
	}
	if !bytes.Equal(gotPerm, compiled.PermissionsJSON) {
		t.Errorf("disk permissions.json does not match compiled.PermissionsJSON")
	}

	// Reject hand-built incomplete or non-RTCC CompiledCharter.
	if _, _, err := WriteCompiled(outRoot, &CompiledCharter{Role: "backend-lead", AgentMarkdown: "## Role\nonly", PermissionsJSON: []byte("{}")}); err == nil {
		t.Errorf("WriteCompiled(non-RTCC) succeeded, want error")
	}
}

type parsedFrontmatter struct {
	Name                     string   `yaml:"name"`
	Description              string   `yaml:"description"`
	Tools                    []string `yaml:"tools"`
	ExcludeDefaultComponents bool     `yaml:"excludeDefaultComponents"`
	MainAgent                bool     `yaml:"mainAgent"`
	Subagent                 bool     `yaml:"subagent"`
	Model                    string   `yaml:"model"`
	CommandExecutionPolicy   string   `yaml:"commandExecutionPolicy"`
}

func splitFrontmatter(t *testing.T, md string) (parsedFrontmatter, string) {
	t.Helper()
	if !strings.HasPrefix(md, "---\n") {
		t.Fatalf("agent.md missing leading YAML frontmatter:\n%s", md)
	}
	rest := md[len("---\n"):]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		t.Fatalf("agent.md missing closing frontmatter delimiter:\n%s", md)
	}
	fmText := rest[:idx]
	body := rest[idx+len("\n---\n"):]
	var fm parsedFrontmatter
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		t.Fatalf("unmarshal agent.md frontmatter: %v\n%s", err, fmText)
	}
	return fm, body
}

func TestBuildPermissionsAnchorsWorktreesAndKeysDeskToSeatID(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatalf("ParseCharter: %v", err)
	}
	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot:    t.TempDir(),
		SeatID:           "backend-lead-2",
		ActiveTickets:    []string{"CO-012"},
		AllowedWorktrees: []string{"t_0ec09f11"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	allow := compiled.Permissions.Permissions.Allow
	for _, want := range []string{
		"read_file(.office/desks/backend-lead-2/**)",
		"write_file(.office/desks/backend-lead-2/**)",
		"read_file(.worktrees/t_0ec09f11/**)",
		"write_file(.worktrees/t_0ec09f11/internal/**)",
		"write_file(.worktrees/t_0ec09f11/cmd/**)",
	} {
		if !slices.Contains(allow, want) {
			t.Errorf("permissions.allow %v missing %q", allow, want)
		}
	}
	for _, forbidden := range []string{
		"write_file(.office/desks/backend-lead/**)",
		"read_file(.office/desks/backend-lead/**)",
		"write_file(internal/**)",
	} {
		if slices.Contains(allow, forbidden) {
			t.Errorf("permissions.allow %v should not contain %q", allow, forbidden)
		}
	}
	deny := compiled.Permissions.Permissions.Deny
	if !slices.Contains(deny, "write_file(.worktrees/t_0ec09f11/web/**)") {
		t.Errorf("permissions.deny %v missing worktree-anchored web/** deny", deny)
	}
}

func TestBuildPermissionsRejectsPeerDeskAllowForDifferentSeatID(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatalf("ParseCharter: %v", err)
	}
	c.PermissionsAllow = append(c.PermissionsAllow, "read_file(.office/desks/backend-lead/notes.md)")
	if _, err := Compile(c, CompileOptions{SeatID: "backend-lead-2"}); err == nil {
		t.Fatalf("expected peer-desk permissions_allow error when SeatID differs from c.Role")
	}
}

func TestRound4CompilerZoneParityAndDenies(t *testing.T) {
	t.Run("active tickets bind worktrees when AllowedWorktrees is empty", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		compiled, err := Compile(c, CompileOptions{
			WorkspaceRoot: t.TempDir(),
			SeatID:        "backend-lead",
			ActiveTickets: []string{"CO-012"},
		})
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		allow := compiled.Permissions.Permissions.Allow
		if slices.Contains(allow, "write_file(.worktrees/*/internal/**)") {
			t.Errorf("permissions.allow %v must not use unbound wildcard when ActiveTickets is set", allow)
		}
		if !slices.Contains(allow, "write_file(.worktrees/CO-012/internal/**)") {
			t.Errorf("permissions.allow %v missing .worktrees/CO-012/internal/**", allow)
		}
	})

	t.Run("single-segment wildcards are not widened to recursive **", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.ReadGlobs = []string{"*", "?"}
		compiled, err := Compile(c, CompileOptions{
			WorkspaceRoot: t.TempDir(),
			SeatID:        "backend-lead",
			ActiveTickets: []string{"CO-012"},
		})
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		allow := compiled.Permissions.Permissions.Allow
		if slices.Contains(allow, "read_file(.worktrees/CO-012/**)") {
			t.Errorf("permissions.allow %v widened single-segment * or ? to recursive **", allow)
		}
		for _, want := range []string{"read_file(.worktrees/CO-012/*)", "read_file(.worktrees/CO-012/?)"} {
			if !slices.Contains(allow, want) {
				t.Errorf("permissions.allow %v missing %q", allow, want)
			}
		}
	})

	t.Run("forbidden globs and deny_permissions anchored to worktree and desk", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.ForbiddenGlobs = append(c.Territory.ForbiddenGlobs, "secret/**")
		c.Forbidden = append(c.Forbidden, ForbiddenRule{
			ID:              "deny-internal-secret",
			Description:     "No writes to internal secret.",
			DenyPermissions: []string{"write_file(internal/secret/**)"},
		})
		compiled, err := Compile(c, CompileOptions{
			WorkspaceRoot: t.TempDir(),
			SeatID:        "backend-1",
			ActiveTickets: []string{"CO-012"},
		})
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		deny := compiled.Permissions.Permissions.Deny
		for _, want := range []string{
			"read_file(.worktrees/CO-012/secret/**)",
			"write_file(.worktrees/CO-012/secret/**)",
			"read_file(.office/desks/backend-1/secret/**)",
			"write_file(.office/desks/backend-1/secret/**)",
			"write_file(.worktrees/CO-012/internal/secret/**)",
			"write_file(.office/desks/backend-1/internal/secret/**)",
		} {
			if !slices.Contains(deny, want) {
				t.Errorf("permissions.deny %v missing %q", deny, want)
			}
		}
	})

	t.Run("own desk allow works when SeatID != Role", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.PermissionsAllow = append(c.PermissionsAllow, "read_file(.office/desks/backend-1/notes.md)")
		compiled, err := Compile(c, CompileOptions{
			WorkspaceRoot: t.TempDir(),
			SeatID:        "backend-1",
			ActiveTickets: []string{"CO-012"},
		})
		if err != nil {
			t.Fatalf("Compile with own-desk SeatID=backend-1 failed: %v", err)
		}
		if !slices.Contains(compiled.Permissions.Permissions.Allow, "read_file(.office/desks/backend-1/notes.md)") {
			t.Errorf("missing own-desk rule in %v", compiled.Permissions.Permissions.Allow)
		}
	})

	t.Run("rejects unassigned worktree in write_globs", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.WriteGlobs = append(c.Territory.WriteGlobs, ".worktrees/CO-999/internal/**")
		if _, err := Compile(c, CompileOptions{
			WorkspaceRoot: t.TempDir(),
			SeatID:        "backend-lead",
			ActiveTickets: []string{"CO-012"},
		}); err == nil {
			t.Fatalf("expected error for unassigned worktree CO-999 in write_globs")
		}
	})
}

func TestRound5CompilerParityAndBlanketGlobs(t *testing.T) {
	t.Run("dotted recursive globs are not widened to full worktree **", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.ReadGlobs = []string{".**", "**/*.*"}
		compiled, err := Compile(c, CompileOptions{
			WorkspaceRoot: t.TempDir(),
			SeatID:        "backend-lead",
			ActiveTickets: []string{"CO-012"},
		})
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		allow := compiled.Permissions.Permissions.Allow
		if slices.Contains(allow, "read_file(.worktrees/CO-012/**)") {
			t.Errorf("permissions.allow %v widened dotted glob to .worktrees/CO-012/**", allow)
		}
		for _, want := range []string{"read_file(.worktrees/CO-012/.**)", "read_file(.worktrees/CO-012/**/*.*)"} {
			if !slices.Contains(allow, want) {
				t.Errorf("permissions.allow %v missing %q", allow, want)
			}
		}
	})

	t.Run("deny file targets are canonicalized before anchoring", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Forbidden = append(c.Forbidden, ForbiddenRule{
			ID:          "non-canonical-denies",
			Description: "Non-canonical file deny targets must normalize cleanly.",
			DenyPermissions: []string{
				`write_file(internal\secret\**)`,
				`read_file(./docs//private/**)`,
			},
		})
		compiled, err := Compile(c, CompileOptions{
			WorkspaceRoot: t.TempDir(),
			SeatID:        "backend-lead",
			ActiveTickets: []string{"CO-012"},
		})
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		deny := compiled.Permissions.Permissions.Deny
		for _, want := range []string{
			"write_file(internal/secret/**)",
			"write_file(.worktrees/CO-012/internal/secret/**)",
			"write_file(.office/desks/backend-lead/internal/secret/**)",
			"read_file(docs/private/**)",
			"read_file(.worktrees/CO-012/docs/private/**)",
			"read_file(.office/desks/backend-lead/docs/private/**)",
		} {
			if !slices.Contains(deny, want) {
				t.Errorf("permissions.deny %v missing canonical rule %q", deny, want)
			}
		}
		for _, rule := range deny {
			if strings.Contains(rule, `\`) || strings.Contains(rule, "./") || strings.Contains(rule, "//") {
				t.Errorf("permissions.deny contains non-canonical rule %q", rule)
			}
		}
	})
}

func TestRound6CompilerCanonicalizesRegexPrefix(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c.Forbidden = append(c.Forbidden, ForbiddenRule{
		ID:          "mixed-case-regex",
		Description: "Mixed-case REGEX prefix must emit lowercase regex:.",
		DenyPermissions: []string{
			`command(REGEX:git\s+Push)`,
			`unsandboxed(ReGeX:rm\s+-rf)`,
		},
	})
	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: t.TempDir(),
		SeatID:        "backend-lead",
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	deny := compiled.Permissions.Permissions.Deny
	for _, want := range []string{
		`command(regex:git\s+Push)`,
		`unsandboxed(regex:rm\s+-rf)`,
	} {
		if !slices.Contains(deny, want) {
			t.Errorf("permissions.deny %v missing canonical lowercase prefix rule %q", deny, want)
		}
	}
	for _, bad := range []string{
		`command(REGEX:git\s+Push)`,
		`unsandboxed(ReGeX:rm\s+-rf)`,
	} {
		if slices.Contains(deny, bad) {
			t.Errorf("permissions.deny %v still contains non-lowercase prefix rule %q", deny, bad)
		}
	}
}
