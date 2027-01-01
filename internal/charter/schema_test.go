package charter

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jbrinkman/kairon/internal/territory"
)

const validBackendLeadCharterYAML = `role: backend-lead
mission: Own Go orchestration, SQLite event spine, governance guards, and daemon APIs.
authority:
  - Split assigned backend tickets into bounded chunks with race-tested Go checks.
  - Delegate bounded subtasks to down-tier Helium subagents within depth limits.
  - Stamp pre_review_ok and submit clean branches to the QA Handoff Tray.
tools:
  - read_file
  - write_file
  - edit_file
  - run_command
  - invoke_subagent
  - send_message
territory:
  role: lead
  department: backend
  read_globs:
    - "**"
  write_globs:
    - "cmd/**"
    - "internal/**"
    - "go.mod"
    - "go.sum"
  forbidden_globs:
    - "web/**"
    - "tests/**"
    - "charters/**"
subagents:
  allowed: true
  max_depth: 1
  down_tier_models:
    - gemini-helium-medium
    - gemini-4-hydrogen-medium
model:
  agy_slug: gemini-4-neon-high
  effort: high
  escalation_models:
    - gemini-4-carbon-high
budget:
  max_usd_per_ticket: 5.0
  knock_budget: 2
escalation:
  - Route routine blockers and cross-department contract changes to @boss.
  - Escalate failed down-tier subtasks strictly up-tier rather than retrying sideways.
forbidden:
  - id: no-merge
    description: Never merge pull requests or push directly to main.
    deny_permissions:
      - "command(git merge)"
      - "command(gh pr merge)"
    deny_actions:
      - "pr.merge"
  - id: no-close-ticket
    description: Never close tickets or bypass QA review.
    deny_actions:
      - "ticket.close"
      - "qa.override"
  - id: no-frontend-or-charters
    description: Never edit frontend paths, QA tests, or charter files.
    forbidden_globs:
      - "web/**"
      - "tests/**"
      - "charters/**"
  - id: no-web-search
    description: Never run external web searches during backend execution.
    forbid_tools:
      - search_web
audit_metrics:
  - first_pass_qa_rate
  - cost_per_passed_ticket
  - rework_loop_count
permissions_allow:
  - "command(go test)"
  - "command(go vet)"
  - "command(git status)"
`

func TestParseCharterValid(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatalf("ParseCharter(valid) unexpected error: %v", err)
	}
	if c.Role != "backend-lead" {
		t.Errorf("Role = %q, want backend-lead", c.Role)
	}
	if c.Territory.Role != territory.RoleLead {
		t.Errorf("Territory.Role = %q, want %q", c.Territory.Role, territory.RoleLead)
	}
	if c.Model.AgySlug != "gemini-4-neon-high" || c.Model.Effort != "high" {
		t.Errorf("Model = %+v, want gemini-4-neon-high/high", c.Model)
	}
	if !c.Subagents.Allowed || c.Subagents.MaxDepth != 1 {
		t.Errorf("Subagents = %+v, want allowed=true max_depth=1", c.Subagents)
	}
	if c.Budget.MaxUSDPerTicket != 5.0 || c.Budget.KnockBudget != 2 {
		t.Errorf("Budget = %+v, want 5.0/2", c.Budget)
	}
	if len(c.Forbidden) != 4 {
		t.Errorf("len(Forbidden) = %d, want 4", len(c.Forbidden))
	}
}

func TestParseCharterRejectsToolTyposAndLegacyNames(t *testing.T) {
	badTools := []string{
		"read_flie",
		"run_comand",
		"read",
		"write",
		"shell",
		"web_search",
		"web_fetch",
		"view_file",
		"write_to_file",
		"replace_file_content",
		"bash",
	}
	for _, bad := range badTools {
		t.Run(bad, func(t *testing.T) {
			raw := strings.Replace(validBackendLeadCharterYAML, "  - read_file", "  - "+bad, 1)
			_, err := ParseCharter([]byte(raw))
			if !errors.Is(err, ErrUnknownTool) {
				t.Fatalf("tool %q: err = %v, want ErrUnknownTool", bad, err)
			}
			if !strings.Contains(err.Error(), bad) {
				t.Errorf("error %q should name offending tool %q", err.Error(), bad)
			}
		})
	}
}

func TestParseCharterRejectsUnknownAgyModelsAndBadEffort(t *testing.T) {
	badModels := []string{
		"gemini-4-neonn-high",
		"gemini-4-carbon-ultra",
		"claude-sonnet-5.5",
		"gpt-4o",
		"unknown-model",
	}
	for _, slug := range badModels {
		t.Run("model/"+slug, func(t *testing.T) {
			raw := strings.Replace(validBackendLeadCharterYAML, "agy_slug: gemini-4-neon-high", "agy_slug: "+slug, 1)
			_, err := ParseCharter([]byte(raw))
			if !errors.Is(err, ErrUnknownModel) {
				t.Fatalf("model %q: err = %v, want ErrUnknownModel", slug, err)
			}
			if !strings.Contains(err.Error(), slug) {
				t.Errorf("error %q should name unknown slug %q", err.Error(), slug)
			}
		})
	}

	t.Run("unknown down_tier_model", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "- gemini-helium-medium", "- gemini-helium-turbo", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrUnknownModel) {
			t.Fatalf("down_tier_model err = %v, want ErrUnknownModel", err)
		}
	})

	t.Run("unknown escalation_model", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "- gemini-4-carbon-high", "- claude-sonnet-5.5", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrUnknownModel) {
			t.Fatalf("escalation_model err = %v, want ErrUnknownModel", err)
		}
	})

	t.Run("invalid effort", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "effort: high", "effort: turbo", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("invalid effort err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("mismatched slug effort suffix", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "effort: high", "effort: low", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("mismatched effort err = %v, want ErrInvalidCharter", err)
		}
	})
}

func TestParseCharterRejectsMissingRequiredSections(t *testing.T) {
	sections := []struct {
		name   string
		remove string
		want   string
	}{
		{"missing role", "role: backend-lead\n", "role"},
		{"missing mission", "mission: Own Go orchestration, SQLite event spine, governance guards, and daemon APIs.\n", "mission"},
		{"missing authority", "authority:\n  - Split assigned backend tickets into bounded chunks with race-tested Go checks.\n  - Delegate bounded subtasks to down-tier Helium subagents within depth limits.\n  - Stamp pre_review_ok and submit clean branches to the QA Handoff Tray.\n", "authority"},
		{"missing tools", "tools:\n  - read_file\n  - write_file\n  - edit_file\n  - run_command\n  - invoke_subagent\n  - send_message\n", "tools"},
		{"missing territory.write_globs", "  write_globs:\n    - \"cmd/**\"\n    - \"internal/**\"\n    - \"go.mod\"\n    - \"go.sum\"\n", "write_globs"},
		{"missing territory.read_globs", "  read_globs:\n    - \"**\"\n", "read_globs"},
		{"missing territory.forbidden_globs", "  forbidden_globs:\n    - \"web/**\"\n    - \"tests/**\"\n    - \"charters/**\"\n", "forbidden_globs"},
		{"missing subagents.allowed", "  allowed: true\n", "allowed"},
		{"missing subagents.max_depth", "  max_depth: 1\n", "max_depth"},
		{"missing subagents.down_tier_models", "  down_tier_models:\n    - gemini-helium-medium\n    - gemini-4-hydrogen-medium\n", "down_tier_models"},
		{"missing model.agy_slug", "  agy_slug: gemini-4-neon-high\n", "agy_slug"},
		{"missing model.effort", "  effort: high\n", "effort"},
		{"missing budget.max_usd_per_ticket", "  max_usd_per_ticket: 5.0\n", "max_usd_per_ticket"},
		{"missing budget.knock_budget", "  knock_budget: 2\n", "knock_budget"},
		{"missing escalation", "escalation:\n  - Route routine blockers and cross-department contract changes to @boss.\n  - Escalate failed down-tier subtasks strictly up-tier rather than retrying sideways.\n", "escalation"},
		{"missing audit_metrics", "audit_metrics:\n  - first_pass_qa_rate\n  - cost_per_passed_ticket\n  - rework_loop_count\n", "audit_metrics"},
	}

	for _, tc := range sections {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(validBackendLeadCharterYAML, tc.remove) {
				t.Fatalf("test fixture does not contain %q", tc.remove)
			}
			raw := strings.Replace(validBackendLeadCharterYAML, tc.remove, "", 1)
			_, err := ParseCharter([]byte(raw))
			if !errors.Is(err, ErrInvalidCharter) {
				t.Fatalf("%s: err = %v, want ErrInvalidCharter", tc.name, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: error %q should mention %q", tc.name, err.Error(), tc.want)
			}
		})
	}
}

func TestParseCharterRejectsUnknownFieldsAndPersonalityKeys(t *testing.T) {
	cases := []struct {
		name  string
		extra string
	}{
		{"unknown top-level key", "unknown_field: true\n"},
		{"personality inside charter", "personality:\n  skin: neon\n"},
		{"welcomeMessage inside charter", "welcomeMessage: hello\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseCharter([]byte(validBackendLeadCharterYAML + "\n" + tc.extra))
			if !errors.Is(err, ErrInvalidCharter) {
				t.Fatalf("%s: err = %v, want ErrInvalidCharter", tc.name, err)
			}
		})
	}
}

func TestParseCharterRejectsSemanticAndForbiddenViolations(t *testing.T) {
	t.Run("prose-only forbidden rule rejected", func(t *testing.T) {
		raw := validBackendLeadCharterYAML + `
  - id: prose-only
    description: Please be nice and do not break anything.
`
		// Insert prose-only inside forbidden block instead of at end of document.
		raw = strings.Replace(validBackendLeadCharterYAML, "audit_metrics:", "  - id: prose-only\n    description: Please do not break things.\naudit_metrics:", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("prose-only forbidden err = %v, want ErrInvalidCharter", err)
		}
		if !strings.Contains(err.Error(), "prose-only") {
			t.Errorf("error %q should name rule id prose-only", err.Error())
		}
	})

	t.Run("forbid_tools conflicts with tools allowlist", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "      - search_web", "      - read_file", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrForbiddenConflict) {
			t.Fatalf("forbid_tools conflict err = %v, want ErrForbiddenConflict", err)
		}
	})

	t.Run("deny_permissions conflicts with permissions_allow", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, `      - "command(git merge)"`, `      - "command(go test)"`, 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrForbiddenConflict) {
			t.Fatalf("deny_permissions conflict err = %v, want ErrForbiddenConflict", err)
		}
	})

	t.Run("subagents disallowed with invoke_subagent tool", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "  allowed: true\n  max_depth: 1\n  down_tier_models:\n    - gemini-helium-medium\n    - gemini-4-hydrogen-medium", "  allowed: false\n  max_depth: 0\n  down_tier_models: []", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("subagents disallowed with tool err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("subagents max_depth exceeds cap", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "max_depth: 1", "max_depth: 4", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("max_depth > 3 err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("blanket write_globs rejected", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, `    - "cmd/**"`, `    - "**"`, 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("blanket write_globs err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("command permission without run_command tool rejected", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "  - run_command\n", "", 1)
		_, err := ParseCharter([]byte(raw))
		if !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("command permission without run_command err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("NaN budget rejected in Go struct validation", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatalf("unexpected parse err: %v", err)
		}
		c.Budget.MaxUSDPerTicket = math.NaN()
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("NaN budget err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("subagents allowed with empty down_tier_models rejected", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, "  down_tier_models:\n    - gemini-helium-medium\n    - gemini-4-hydrogen-medium", "  down_tier_models: []", 1)
		if _, err := ParseCharter([]byte(raw)); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("allowed=true with empty down_tier_models err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("write_globs exact conflict with forbidden_globs rejected", func(t *testing.T) {
		raw := strings.Replace(validBackendLeadCharterYAML, `    - "go.sum"`, `    - "web/**"`, 1)
		if _, err := ParseCharter([]byte(raw)); !errors.Is(err, ErrForbiddenConflict) {
			t.Fatalf("write_globs conflict err = %v, want ErrForbiddenConflict", err)
		}
	})

	t.Run("permissions_allow targeting forbidden_glob rejected", func(t *testing.T) {
		raw := validBackendLeadCharterYAML + "  - \"write_file(web/app.tsx)\"\n"
		if _, err := ParseCharter([]byte(raw)); !errors.Is(err, ErrForbiddenConflict) {
			t.Fatalf("permissions_allow targeting forbidden_glob err = %v, want ErrForbiddenConflict", err)
		}
	})

	t.Run("duplicate YAML keys rejected", func(t *testing.T) {
		raw := validBackendLeadCharterYAML + "role: backend-lead\n"
		if _, err := ParseCharter([]byte(raw)); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("duplicate key err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("overbroad write_globs rejected consistently with ValidatePermissionRule", func(t *testing.T) {
		for _, bad := range []string{"**/*.*", "*.*", "~/**", "foo(bar)/a.go", "cmd/\nfoo", " cmd/**"} {
			t.Run(bad, func(t *testing.T) {
				c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
				if err != nil {
					t.Fatal(err)
				}
				// Even with write_file removed, Validate() must still reject invalid/overbroad write_globs.
				c.Tools = []string{"read_file"}
				c.PermissionsAllow = nil
				c.Subagents = SubagentSpec{Allowed: false, MaxDepth: 0, DownTierModels: []string{}}
				c.Territory.WriteGlobs = []string{bad}
				if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
					t.Fatalf("write_globs [%q] Validate() err = %v, want ErrInvalidCharter", bad, err)
				}
			})
		}
	})

	t.Run("malformed forbidden_globs and read_globs rejected", func(t *testing.T) {
		for _, bad := range []string{"secret)file", "secret(file", "secret(a)file", "secret\nfile", "secret	file", " secret.pem", "secret.pem "} {
			t.Run("forbidden/"+bad, func(t *testing.T) {
				c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
				if err != nil {
					t.Fatal(err)
				}
				c.Forbidden = append(c.Forbidden, ForbiddenRule{
					ID:             "bad-glob",
					Description:    "Bad glob test.",
					ForbiddenGlobs: []string{bad},
				})
				if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
					t.Fatalf("forbidden_globs [%q] Validate() err = %v, want ErrInvalidCharter", bad, err)
				}
			})
			t.Run("read/"+bad, func(t *testing.T) {
				c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
				if err != nil {
					t.Fatal(err)
				}
				c.Territory.ReadGlobs = []string{bad}
				if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
					t.Fatalf("read_globs [%q] Validate() err = %v, want ErrInvalidCharter", bad, err)
				}
			})
		}
	})

	t.Run("subagents disallowed with multiple control tools returns deterministic error", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Subagents = SubagentSpec{Allowed: false, MaxDepth: 0, DownTierModels: []string{}}
		c.Tools = []string{"read_file", "manage_subagents", "invoke_subagent", "define_subagent"}
		c.PermissionsAllow = nil
		for i := 0; i < 20; i++ {
			err := c.Validate()
			if !errors.Is(err, ErrInvalidCharter) {
				t.Fatalf("iter %d: err = %v, want ErrInvalidCharter", i, err)
			}
			if !strings.Contains(err.Error(), `"define_subagent"`) {
				t.Fatalf("iter %d: err = %q, want deterministic first sorted tool define_subagent", i, err.Error())
			}
		}
	})

	t.Run("multi-document YAML rejected", func(t *testing.T) {
		raw := validBackendLeadCharterYAML + "\n---\nrole: extra\n"
		if _, err := ParseCharter([]byte(raw)); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("multi-doc YAML err = %v, want ErrInvalidCharter", err)
		}
	})
}

func TestLoadCharterFileChecksRoleMatchesDirectory(t *testing.T) {
	dir := t.TempDir()
	goodDir := filepath.Join(dir, "charters", "backend-lead")
	if err := os.MkdirAll(goodDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goodPath := filepath.Join(goodDir, "charter.yaml")
	if err := os.WriteFile(goodPath, []byte(validBackendLeadCharterYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCharterFile(goodPath); err != nil {
		t.Fatalf("LoadCharterFile(matching dir) unexpected error: %v", err)
	}

	wrongDir := filepath.Join(dir, "charters", "frontend-lead")
	if err := os.MkdirAll(wrongDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wrongPath := filepath.Join(wrongDir, "charter.yaml")
	if err := os.WriteFile(wrongPath, []byte(validBackendLeadCharterYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCharterFile(wrongPath); !errors.Is(err, ErrInvalidCharter) {
		t.Fatalf("LoadCharterFile(mismatched dir) err = %v, want ErrInvalidCharter", err)
	}

	t.Run("bare relative charter.yaml in matching role dir succeeds", func(t *testing.T) {
		t.Chdir(goodDir)
		for _, rel := range []string{"charter.yaml", "." + string(filepath.Separator) + "charter.yaml"} {
			if _, err := LoadCharterFile(rel); err != nil {
				t.Fatalf("LoadCharterFile(%q) in matching dir unexpected error: %v", rel, err)
			}
		}
	})

	t.Run("bare relative charter.yaml in mismatched role dir fails", func(t *testing.T) {
		t.Chdir(wrongDir)
		if _, err := LoadCharterFile("charter.yaml"); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("LoadCharterFile(charter.yaml) in mismatched dir err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("case-insensitive CHARTER.YAML in mismatched role dir fails", func(t *testing.T) {
		upperDir := filepath.Join(dir, "charters", "qa-verifier")
		if err := os.MkdirAll(upperDir, 0o755); err != nil {
			t.Fatal(err)
		}
		upperPath := filepath.Join(upperDir, "CHARTER.YAML")
		if err := os.WriteFile(upperPath, []byte(validBackendLeadCharterYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCharterFile(upperPath); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("LoadCharterFile(CHARTER.YAML in mismatched dir) err = %v, want ErrInvalidCharter", err)
		}
	})
}

func TestValidateRejectsEscapingPermissionsAllowAndCaseFoldedConflicts(t *testing.T) {
	escapeRules := []string{
		"read_file(/etc/passwd)",
		"read_file(~/.ssh/id_rsa)",
		"write_file(../web/app.ts)",
		"write_file(./internal/a.go)",
		`write_file(web\app.ts)`,
	}
	for _, rule := range escapeRules {
		t.Run(rule, func(t *testing.T) {
			c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
			if err != nil {
				t.Fatal(err)
			}
			c.PermissionsAllow = append(c.PermissionsAllow, rule)
			if err := c.Validate(); err == nil {
				t.Fatalf("Validate() accepted escaping permissions_allow %q", rule)
			}
		})
	}
	// Peer-desk ownership checks are deferred to Compile where the effective SeatID is known.
	for _, rule := range []string{
		"read_file(.office/desks/frontend-lead/notes.md)",
		"write_file(.office/desks/FRONTEND-LEAD/notes.md)",
	} {
		t.Run("compile_rejects_peer_desk_"+rule, func(t *testing.T) {
			c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
			if err != nil {
				t.Fatal(err)
			}
			c.PermissionsAllow = append(c.PermissionsAllow, rule)
			if _, err := Compile(c, CompileOptions{SeatID: "backend-lead"}); err == nil {
				t.Fatalf("Compile() accepted peer-desk permissions_allow %q", rule)
			}
		})
	}

	conflictRules := []string{
		"write_file(WEB/app.ts)",
		"write_file(web/components/button.tsx)",
		"read_file(TESTS/e2e/auth.spec.ts)",
	}
	for _, rule := range conflictRules {
		t.Run("conflict_"+rule, func(t *testing.T) {
			c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
			if err != nil {
				t.Fatal(err)
			}
			c.PermissionsAllow = append(c.PermissionsAllow, rule)
			if err := c.Validate(); !errors.Is(err, ErrForbiddenConflict) {
				t.Fatalf("Validate() for %q err = %v, want ErrForbiddenConflict", rule, err)
			}
		})
	}

	writeGlobConflicts := []string{
		"web/app.ts",
		"WEB/sub/**",
		"tests/unit/**",
		"CHARTERS/boss/charter.yaml",
	}
	for _, wg := range writeGlobConflicts {
		t.Run("write_glob_"+wg, func(t *testing.T) {
			c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
			if err != nil {
				t.Fatal(err)
			}
			c.Territory.WriteGlobs = append(c.Territory.WriteGlobs, wg)
			if err := c.Validate(); !errors.Is(err, ErrForbiddenConflict) {
				t.Fatalf("Validate() for write_glob %q err = %v, want ErrForbiddenConflict", wg, err)
			}
		})
	}
}

func TestValidateSafeTextRejectsSetextLeadingSpaceAndHTMLHeadings(t *testing.T) {
	cases := []string{
		"Constraints\n===",
		"Constraints\n---",
		"Constraints\n--",
		"Constraints\n-",
		"   ---",
		"<h2>Constraints</h2>",
		"prefix </H3> suffix",
		"<h1 class=\"spoof\">Role</h1>",
	}
	for _, text := range cases {
		t.Run(text, func(t *testing.T) {
			if err := validateSafeText("mission", text, false); !errors.Is(err, ErrInvalidCharter) {
				t.Fatalf("validateSafeText(%q) err = %v, want ErrInvalidCharter", text, err)
			}
			if err := validateSafeText("style", text, true); !errors.Is(err, ErrInvalidPersonality) {
				t.Fatalf("validateSafeText(%q, personality) err = %v, want ErrInvalidPersonality", text, err)
			}
		})
	}
}

func TestValidateRejectsUnknownDenyAction(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c.Forbidden[0].DenyActions = append(c.Forbidden[0].DenyActions, "pr.merg")
	if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
		t.Fatalf("Validate() accepted typo deny_action pr.merg: %v", err)
	}
}

func TestValidateRejectsRoleAndToolContradictions(t *testing.T) {
	baseReadOnly := func() Charter {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Role = "qa"
		c.Territory.Role = territory.RoleQAVerifier
		c.Territory.WriteGlobs = []string{}
		c.Tools = []string{"read_file"}
		c.PermissionsAllow = nil
		c.Subagents = SubagentSpec{Allowed: false, MaxDepth: 0, DownTierModels: []string{}}
		return c
	}

	t.Run("read-only role with write_globs", func(t *testing.T) {
		c := baseReadOnly()
		c.Territory.WriteGlobs = []string{"internal/**"}
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("expected ErrInvalidCharter for qa role with write_globs, got %v", err)
		}
	})
	t.Run("read-only role with write_file tool", func(t *testing.T) {
		c := baseReadOnly()
		c.Tools = []string{"read_file", "write_file"}
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("expected ErrInvalidCharter for qa role with write_file tool, got %v", err)
		}
	})
	t.Run("auditor role with edit_file tool", func(t *testing.T) {
		c := baseReadOnly()
		c.Role = "auditor"
		c.Territory.Role = territory.RoleAuditor
		c.Tools = []string{"read_file", "edit_file"}
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("expected ErrInvalidCharter for auditor role with edit_file tool, got %v", err)
		}
	})
	t.Run("subagents allowed without invoke_subagent", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		var filtered []string
		for _, tool := range c.Tools {
			if tool != "invoke_subagent" {
				filtered = append(filtered, tool)
			}
		}
		c.Tools = filtered
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("expected ErrInvalidCharter for subagents.allowed without invoke_subagent, got %v", err)
		}
	})
}

func TestValidateRejectsNonLowerTierDownTierModels(t *testing.T) {
	cases := []struct {
		name     string
		parent   string
		effort   string
		downTier string
	}{
		{"same model", "gemini-4-neon-high", "high", "gemini-4-neon-high"},
		{"peer tier model", "gemini-4-neon-high", "high", "gemini-4-carbon-high"},
		{"higher tier model", "gemini-4-hydrogen-medium", "medium", "gemini-4-neon-high"},
		{"same family different effort", "gemini-4-hydrogen-high", "high", "gemini-4-hydrogen-low"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
			if err != nil {
				t.Fatal(err)
			}
			c.Model.AgySlug = tc.parent
			c.Model.Effort = tc.effort
			c.Subagents.DownTierModels = []string{tc.downTier}
			if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
				t.Fatalf("Validate(%s -> %s) err = %v, want ErrInvalidCharter", tc.parent, tc.downTier, err)
			}
		})
	}
}

func TestRound4SchemaZoneAndTerritoryValidation(t *testing.T) {
	t.Run("rejects .office and .office/desks and .office/handoff globs", func(t *testing.T) {
		for _, bad := range []string{
			".office/**",
			".office/desks",
			".office/desks/**",
			".office/handoff/**",
			".OFFICE/DESKS/**",
		} {
			c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
			if err != nil {
				t.Fatal(err)
			}
			c.Territory.WriteGlobs = append(c.Territory.WriteGlobs, bad)
			if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
				t.Errorf("Validate(write_globs += %q) err = %v, want ErrInvalidCharter", bad, err)
			}
		}
	})

	t.Run("rejects permissions_allow file target outside role territory", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.ReadGlobs = []string{"docs/**"}
		c.PermissionsAllow = []string{"read_file(internal/secret/**)"}
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("expected ErrInvalidCharter for out-of-territory permissions_allow, got %v", err)
		}
	})

	t.Run("rejects unanchored forbidden glob matching desk-prefixed permissions_allow", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.ForbiddenGlobs = append(c.Territory.ForbiddenGlobs, "secrets/**")
		c.PermissionsAllow = []string{"read_file(.office/desks/backend-lead/secrets/key.pem)"}
		if err := c.Validate(); !errors.Is(err, ErrForbiddenConflict) {
			t.Fatalf("expected ErrForbiddenConflict for desk-prefixed forbidden permissions_allow, got %v", err)
		}
	})
}

func TestRound5SchemaGlobContainmentAndParity(t *testing.T) {
	t.Run("rejects permissions_allow glob widening beyond declared territory", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(*Charter)
		}{
			{
				name: "read docs/* widened to docs/**",
				setup: func(c *Charter) {
					c.Territory.ReadGlobs = []string{"docs/*"}
					c.PermissionsAllow = []string{"read_file(docs/**)"}
				},
			},
			{
				name: "write internal/* widened to internal/**",
				setup: func(c *Charter) {
					c.Territory.WriteGlobs = []string{"internal/*"}
					c.PermissionsAllow = []string{"write_file(internal/**)"}
				},
			},
			{
				name: "read docs/? widened to docs/*",
				setup: func(c *Charter) {
					c.Territory.ReadGlobs = []string{"docs/?"}
					c.PermissionsAllow = []string{"read_file(docs/*)"}
				},
			},
			{
				name: "read .** does not cover internal/secret/**",
				setup: func(c *Charter) {
					c.Territory.ReadGlobs = []string{".**"}
					c.PermissionsAllow = []string{"read_file(internal/secret/**)"}
				},
			},
			{
				name: "read **/*.* does not cover Makefile",
				setup: func(c *Charter) {
					c.Territory.ReadGlobs = []string{"**/*.*"}
					c.PermissionsAllow = []string{"read_file(Makefile)"}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
				if err != nil {
					t.Fatal(err)
				}
				tc.setup(&c)
				if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
					t.Fatalf("Validate(%s) err = %v, want ErrInvalidCharter", tc.name, err)
				}
			})
		}
	})

	t.Run("accepts permissions_allow glob subset inside char class", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.ReadGlobs = []string{"docs/[ab]/**"}
		c.PermissionsAllow = []string{"read_file(docs/[a]/**)"}
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate(docs/[a]/** under docs/[ab]/**) unexpected err: %v", err)
		}
	})

	t.Run("rejects worktree-prefixed territory read_globs and write_globs", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			setup func(*Charter)
		}{
			{
				name:  "read_globs .worktrees/CO-012/docs/**",
				setup: func(c *Charter) { c.Territory.ReadGlobs = []string{".worktrees/CO-012/docs/**"} },
			},
			{
				name:  "write_globs .worktrees/CO-012/internal/**",
				setup: func(c *Charter) { c.Territory.WriteGlobs = []string{".worktrees/CO-012/internal/**"} },
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
				if err != nil {
					t.Fatal(err)
				}
				tc.setup(&c)
				if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
					t.Fatalf("Validate(%s) err = %v, want ErrInvalidCharter", tc.name, err)
				}
			})
		}
	})

	t.Run("ValidateDenyPermissionRule validates regex and file targets", func(t *testing.T) {
		for _, bad := range []string{
			`command(regex:[unclosed)`,
			`unsandboxed(regex:(abc)`,
			`command(regex:)`,
			`write_file(../secret/**)`,
			`write_file(/etc/passwd)`,
			`write_file(C:\secret\**)`,
			`read_file(~/secret/**)`,
			`read_file(.)`,
		} {
			if err := ValidateDenyPermissionRule(bad); err == nil {
				t.Errorf("ValidateDenyPermissionRule(%q) = nil, want error", bad)
			}
		}
		for _, good := range []string{
			`command(regex:git\s+push)`,
			`unsandboxed(regex:rm\s+-rf)`,
			`write_file(./internal/secret/**)`,
			`write_file(internal//secret/**)`,
			`write_file(internal\secret\**)`,
		} {
			if err := ValidateDenyPermissionRule(good); err != nil {
				t.Errorf("ValidateDenyPermissionRule(%q) unexpected err: %v", good, err)
			}
		}
	})
}

func TestRound6SchemaCharClassAndDenyConflictNormalization(t *testing.T) {
	t.Run("bang inside character class is literal not negation", func(t *testing.T) {
		if globCovers("docs/[!a]/**", "docs/[b]/**") {
			t.Fatal("globCovers(docs/[!a]/**, docs/[b]/**) = true, want false")
		}
		if !globCovers("docs/[^a]/**", "docs/[b]/**") {
			t.Fatal("globCovers(docs/[^a]/**, docs/[b]/**) = false, want true")
		}
		if !globCovers("docs/[!a]/**", "docs/[!]/**") {
			t.Fatal("globCovers(docs/[!a]/**, docs/[!]/**) = false, want true")
		}
		if !globCovers("docs/[!a]/**", "docs/[a]/**") {
			t.Fatal("globCovers(docs/[!a]/**, docs/[a]/**) = false, want true")
		}

		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.ReadGlobs = []string{"docs/[!a]/**"}
		c.PermissionsAllow = []string{"read_file(docs/[b]/**)"}
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("Validate(docs/[b]/** under docs/[!a]/**) err = %v, want ErrInvalidCharter", err)
		}
	})

	t.Run("uncleaned file deny target still conflicts with permissions_allow", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.WriteGlobs = []string{"internal/**"}
		c.PermissionsAllow = []string{"write_file(internal/secret/**)"}
		c.Forbidden = append(c.Forbidden, ForbiddenRule{
			ID:              "deny-secret",
			Description:     "Normalized deny conflicts with allow.",
			DenyPermissions: []string{"write_file(./internal/secret/**)"},
		})
		if err := c.Validate(); !errors.Is(err, ErrForbiddenConflict) {
			t.Fatalf("Validate(allow internal/secret/** vs deny ./internal/secret/**) err = %v, want ErrForbiddenConflict", err)
		}
	})

	t.Run("reverse uncleaned allow target is rejected as invalid charter", func(t *testing.T) {
		c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
		if err != nil {
			t.Fatal(err)
		}
		c.Territory.WriteGlobs = []string{"internal/**"}
		c.PermissionsAllow = []string{"write_file(./internal/secret/**)"}
		c.Forbidden = append(c.Forbidden, ForbiddenRule{
			ID:              "deny-secret",
			Description:     "Canonical deny alongside uncleaned allow.",
			DenyPermissions: []string{"write_file(internal/secret/**)"},
		})
		if err := c.Validate(); !errors.Is(err, ErrInvalidCharter) {
			t.Fatalf("Validate(allow ./internal/secret/** vs deny internal/secret/**) err = %v, want ErrInvalidCharter", err)
		}
	})
}
