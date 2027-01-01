package charter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jbrinkman/kairon/internal/acp"
	"github.com/jbrinkman/kairon/internal/territory"
)

func setupEnforcerWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	for _, rel := range []string{
		".office/desks/backend-lead/notes.md",
		".office/desks/frontend-lead/notes.md",
		".worktrees/CO-012/internal/charter/a.go",
		".worktrees/CO-012/web/app.tsx",
		".worktrees/CO-012/charters/boss/charter.yaml",
	} {
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

func TestEnforcerEnforcesTerritoryToolsActionsAndSubagents(t *testing.T) {
	ws := setupEnforcerWorkspace(t)
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: ws,
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	enf, err := NewEnforcer(compiled)
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}

	// Verify Enforcer satisfies acp.PathAuthorizer directly.
	var _ acp.PathAuthorizer = enf
	if enf.PathAuthorizer() == nil {
		t.Fatal("PathAuthorizer() returned nil")
	}

	ctx := context.Background()
	ownDesk := filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")
	peerDesk := filepath.Join(ws, ".office", "desks", "frontend-lead", "notes.md")
	backendFile := filepath.Join(ws, ".worktrees", "CO-012", "internal", "charter", "a.go")
	frontendFile := filepath.Join(ws, ".worktrees", "CO-012", "web", "app.tsx")
	charterFile := filepath.Join(ws, ".worktrees", "CO-012", "charters", "boss", "charter.yaml")

	// Path authorization via compiled territory.Policy.
	if err := enf.AuthorizePath(ctx, acp.FileOpWrite, ownDesk); err != nil {
		t.Errorf("own desk write denied: %v", err)
	}
	if err := enf.AuthorizePath(ctx, acp.FileOpWrite, backendFile); err != nil {
		t.Errorf("backend worktree write denied: %v", err)
	}
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, peerDesk); !errors.Is(err, territory.ErrTerritoryDenied) {
		t.Errorf("peer desk read err = %v, want ErrTerritoryDenied", err)
	}
	if err := enf.AuthorizePath(ctx, acp.FileOpWrite, frontendFile); !errors.Is(err, territory.ErrTerritoryDenied) {
		t.Errorf("forbidden frontend write err = %v, want ErrTerritoryDenied", err)
	}
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, charterFile); !errors.Is(err, territory.ErrTerritoryDenied) {
		t.Errorf("forbidden charter read err = %v, want ErrTerritoryDenied", err)
	}

	// Tool allowlist & forbidden tools enforcement.
	for _, allowed := range []string{"read_file", "write_file", "edit_file", "run_command", "invoke_subagent", "send_message"} {
		if err := enf.AuthorizeTool(allowed); err != nil {
			t.Errorf("AuthorizeTool(%q) denied: %v", allowed, err)
		}
	}
	for _, denied := range []string{"search_web", "generate_image", "shell", ""} {
		if err := enf.AuthorizeTool(denied); !errors.Is(err, ErrToolForbidden) {
			t.Errorf("AuthorizeTool(%q) err = %v, want ErrToolForbidden", denied, err)
		}
	}

	// Pre-tool hook checks both tool allowlist and territory paths.
	if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "write_file", Paths: []string{backendFile}}); err != nil {
		t.Errorf("AuthorizeToolCall(allowed write) failed: %v", err)
	}
	if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "write_file", Paths: []string{frontendFile}}); !errors.Is(err, territory.ErrTerritoryDenied) {
		t.Errorf("AuthorizeToolCall(forbidden path) err = %v, want ErrTerritoryDenied", err)
	}
	if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "view_file", Paths: []string{backendFile}}); !errors.Is(err, ErrToolForbidden) {
		t.Errorf("AuthorizeToolCall(legacy tool) err = %v, want ErrToolForbidden", err)
	}
	if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "write_file", Action: territory.ToolActionRead, Paths: []string{backendFile}}); !errors.Is(err, ErrToolForbidden) {
		t.Errorf("AuthorizeToolCall(write_file downgraded to read) err = %v, want ErrToolForbidden", err)
	}

	// Governance actions enforcement.
	for _, act := range []string{"pr.merge", "ticket.close", "qa.override"} {
		if err := enf.AuthorizeAction(act); !errors.Is(err, ErrActionForbidden) {
			t.Errorf("AuthorizeAction(%q) err = %v, want ErrActionForbidden", act, err)
		}
	}
	if err := enf.AuthorizeAction("handoff.submit"); err != nil {
		t.Errorf("AuthorizeAction(handoff.submit) unexpected err: %v", err)
	}
	if err := enf.AuthorizeAction(""); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizeAction(empty) err = %v, want ErrActionForbidden", err)
	}

	// Subagent depth and down-tier model enforcement.
	if err := enf.AuthorizeSubagent(1, "gemini-helium-medium"); err != nil {
		t.Errorf("AuthorizeSubagent(1, helium) denied: %v", err)
	}
	if err := enf.AuthorizeSubagent(2, "gemini-helium-medium"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizeSubagent(depth 2 > max 1) err = %v, want ErrActionForbidden", err)
	}
	if err := enf.AuthorizeSubagent(0, "gemini-helium-medium"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizeSubagent(depth 0) err = %v, want ErrActionForbidden", err)
	}
	if err := enf.AuthorizeSubagent(1, "gemini-4-carbon-high"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizeSubagent(non-down-tier model) err = %v, want ErrActionForbidden", err)
	}
}

func TestEnforcerAuthorizePathEnforcesFileToolCapabilities(t *testing.T) {
	ws := t.TempDir()
	for _, rel := range []string{
		".office/desks/fresh-eyes-auditor/notes.md",
		".office/desks/readonly-lead/notes.md",
		".office/desks/pure-advisor/secret.md",
		".office/desks/edit-only-lead/notes.md",
		".office/handoff/CO-012/notes.md",
		".worktrees/CO-012/internal/a.go",
	} {
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ctx := context.Background()

	buildEnforcer := func(t *testing.T, role string, tRole territory.Role, tools, writeGlobs, forbidTools []string) *Enforcer {
		t.Helper()
		c := Charter{
			Role:      role,
			Mission:   "Test file tool capability enforcement in AuthorizePath.",
			Authority: []string{"Perform scoped checks."},
			Tools:     tools,
			Territory: TerritorySpec{
				Role:           tRole,
				ReadGlobs:      []string{"**"},
				WriteGlobs:     writeGlobs,
				ForbiddenGlobs: []string{"**/*.pem"},
			},
			Subagents: SubagentSpec{
				Allowed:        false,
				MaxDepth:       0,
				DownTierModels: []string{},
			},
			Model: ModelSpec{
				AgySlug: "gemini-4-hydrogen-medium",
				Effort:  "medium",
			},
			Budget: BudgetSpec{
				MaxUSDPerTicket: 2.0,
				KnockBudget:     0,
			},
			Escalation: []string{"Escalate to @boss."},
			Forbidden: []ForbiddenRule{
				{
					ID:          "forbid-file-tools",
					Description: "Enforce tool restrictions in Go code.",
					ForbidTools: forbidTools,
					DenyActions: []string{"pr.merge"},
				},
			},
			AuditMetrics: []string{"policy_compliance"},
		}
		compiled, err := Compile(c, CompileOptions{
			WorkspaceRoot: ws,
			ActiveTickets: []string{"CO-012"},
		})
		if err != nil {
			t.Fatalf("Compile(%s): %v", role, err)
		}
		enf, err := NewEnforcer(compiled)
		if err != nil {
			t.Fatalf("NewEnforcer(%s): %v", role, err)
		}
		return enf
	}

	t.Run("read-only auditor cannot write own desk", func(t *testing.T) {
		enf := buildEnforcer(t, "fresh-eyes-auditor", territory.RoleAuditor, []string{"read_file"}, []string{}, []string{"write_file", "edit_file"})
		ownDesk := filepath.Join(ws, ".office", "desks", "fresh-eyes-auditor", "tamper.md")
		if err := enf.AuthorizePath(ctx, acp.FileOpWrite, ownDesk); !errors.Is(err, acp.ErrPathDenied) || !errors.Is(err, ErrToolForbidden) {
			t.Errorf("read-only auditor own-desk write err = %v, want both acp.ErrPathDenied and ErrToolForbidden", err)
		}
		if err := enf.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".office", "desks", "fresh-eyes-auditor", "notes.md")); err != nil {
			t.Errorf("read-only auditor own-desk read unexpected err: %v", err)
		}
	})

	t.Run("read-only lead cannot write open handoff tray", func(t *testing.T) {
		enf := buildEnforcer(t, "readonly-lead", territory.RoleLead, []string{"read_file"}, []string{}, []string{"write_file", "edit_file"})
		handoffNotes := filepath.Join(ws, ".office", "handoff", "CO-012", "notes.md")
		if err := enf.AuthorizePath(ctx, acp.FileOpWrite, handoffNotes); !errors.Is(err, acp.ErrPathDenied) || !errors.Is(err, ErrToolForbidden) {
			t.Errorf("read-only lead handoff write err = %v, want both acp.ErrPathDenied and ErrToolForbidden", err)
		}
	})

	t.Run("no-file-tools role cannot read or write own desk", func(t *testing.T) {
		enf := buildEnforcer(t, "pure-advisor", territory.RoleAuditor, []string{}, []string{}, []string{"read_file", "write_file", "edit_file"})
		deskSecret := filepath.Join(ws, ".office", "desks", "pure-advisor", "secret.md")
		if err := enf.AuthorizePath(ctx, acp.FileOpRead, deskSecret); !errors.Is(err, acp.ErrPathDenied) || !errors.Is(err, ErrToolForbidden) {
			t.Errorf("no-tools role desk read err = %v, want both acp.ErrPathDenied and ErrToolForbidden", err)
		}
		if err := enf.AuthorizePath(ctx, acp.FileOpWrite, deskSecret); !errors.Is(err, acp.ErrPathDenied) || !errors.Is(err, ErrToolForbidden) {
			t.Errorf("no-tools role desk write err = %v, want both acp.ErrPathDenied and ErrToolForbidden", err)
		}
	})

	t.Run("edit_file alone grants write capability but not read capability", func(t *testing.T) {
		enf := buildEnforcer(t, "edit-only-lead", territory.RoleLead, []string{"edit_file"}, []string{"internal/**"}, []string{"read_file", "write_file"})
		workFile := filepath.Join(ws, ".worktrees", "CO-012", "internal", "a.go")
		if err := enf.AuthorizePath(ctx, acp.FileOpWrite, workFile); err != nil {
			t.Errorf("edit_file-only write unexpected err: %v", err)
		}
		if err := enf.AuthorizePath(ctx, acp.FileOpRead, workFile); !errors.Is(err, acp.ErrPathDenied) || !errors.Is(err, ErrToolForbidden) {
			t.Errorf("edit_file-only read err = %v, want both acp.ErrPathDenied and ErrToolForbidden", err)
		}
	})
}

func TestEnforcerEnforcesForbiddenGlobsAcrossAllTerritoryZones(t *testing.T) {
	ws := setupEnforcerWorkspace(t)
	for _, rel := range []string{
		".office/desks/backend-lead/private-key.pem",
		".office/desks/backend-lead/secrets/token.txt",
		".office/handoff/CO-012/private-key.pem",
		".office/handoff/CO-012/secrets/token.txt",
		".office/handoff/CO-012/summary.md",
	} {
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c.Forbidden = append(c.Forbidden, ForbiddenRule{
		ID:             "no-secrets",
		Description:    "Never read or modify secret key files.",
		ForbiddenGlobs: []string{"**/*.pem", "secrets/**"},
	})
	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: ws,
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	enf, err := NewEnforcer(compiled)
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}

	ctx := context.Background()
	deskDir := filepath.Join(ws, ".office", "desks", "backend-lead")
	handoffDir := filepath.Join(ws, ".office", "handoff", "CO-012")
	deskPem := filepath.Join(deskDir, "private-key.pem")
	deskSecret := filepath.Join(deskDir, "secrets", "token.txt")
	handoffPem := filepath.Join(handoffDir, "private-key.pem")
	handoffSecret := filepath.Join(handoffDir, "secrets", "token.txt")

	for _, tc := range []struct {
		name string
		path string
	}{
		{"desk .pem", deskPem},
		{"desk secrets/**", deskSecret},
		{"handoff .pem", handoffPem},
		{"handoff secrets/**", handoffSecret},
	} {
		for _, op := range []acp.FileOp{acp.FileOpRead, acp.FileOpWrite} {
			if err := enf.AuthorizePath(ctx, op, tc.path); !errors.Is(err, acp.ErrPathDenied) || !errors.Is(err, territory.ErrTerritoryDenied) {
				t.Errorf("AuthorizePath(%s, %s) err = %v, want acp.ErrPathDenied + ErrTerritoryDenied", op, tc.name, err)
			}
		}
		if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "read_file", Paths: []string{tc.path}}); !errors.Is(err, territory.ErrTerritoryDenied) {
			t.Errorf("AuthorizeToolCall(read_file, %s) err = %v, want ErrTerritoryDenied", tc.name, err)
		}
		if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "write_file", Paths: []string{tc.path}}); !errors.Is(err, territory.ErrTerritoryDenied) {
			t.Errorf("AuthorizeToolCall(write_file, %s) err = %v, want ErrTerritoryDenied", tc.name, err)
		}
	}

	// Relative path via Cwd in AuthorizeToolCall must also be denied.
	if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "read_file", Cwd: deskDir, Paths: []string{"private-key.pem"}}); !errors.Is(err, territory.ErrTerritoryDenied) {
		t.Errorf("AuthorizeToolCall(relative desk .pem) err = %v, want ErrTerritoryDenied", err)
	}

	// Symlink inside desk pointing to forbidden .pem file must also be denied after symlink resolution.
	symlinkPath := filepath.Join(deskDir, "alias.txt")
	if err := os.Symlink(deskPem, symlinkPath); err == nil {
		if err := enf.AuthorizePath(ctx, acp.FileOpRead, symlinkPath); !errors.Is(err, territory.ErrTerritoryDenied) {
			t.Errorf("AuthorizePath(symlink -> desk .pem) err = %v, want ErrTerritoryDenied", err)
		}
		if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "read_file", Paths: []string{symlinkPath}}); !errors.Is(err, territory.ErrTerritoryDenied) {
			t.Errorf("AuthorizeToolCall(symlink -> desk .pem) err = %v, want ErrTerritoryDenied", err)
		}
	}

	// Non-forbidden desk and handoff files remain allowed.
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(deskDir, "notes.md")); err != nil {
		t.Errorf("non-forbidden desk read unexpected err: %v", err)
	}
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(handoffDir, "summary.md")); err != nil {
		t.Errorf("non-forbidden handoff read unexpected err: %v", err)
	}

	// Workspace-relative forbidden_glob (e.g. .office/desks/**) must also deny desk access.
	c2, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c2.Territory.ForbiddenGlobs = append(c2.Territory.ForbiddenGlobs, ".office/desks/**")
	comp2, err := Compile(c2, CompileOptions{WorkspaceRoot: ws, ActiveTickets: []string{"CO-012"}})
	if err != nil {
		t.Fatalf("Compile(forbid desks): %v", err)
	}
	enf2, err := NewEnforcer(comp2)
	if err != nil {
		t.Fatalf("NewEnforcer(forbid desks): %v", err)
	}
	if err := enf2.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(deskDir, "notes.md")); !errors.Is(err, territory.ErrTerritoryDenied) {
		t.Errorf("workspace-relative forbidden_glob .office/desks/** err = %v, want ErrTerritoryDenied", err)
	}
}

func TestEnforcerNilFailClosed(t *testing.T) {
	var enf *Enforcer
	ctx := context.Background()
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, "/tmp/x"); !errors.Is(err, territory.ErrTerritoryDenied) {
		t.Errorf("nil AuthorizePath err = %v, want ErrTerritoryDenied", err)
	}
	if err := enf.AuthorizeTool("read_file"); !errors.Is(err, ErrToolForbidden) {
		t.Errorf("nil AuthorizeTool err = %v, want ErrToolForbidden", err)
	}
	if err := enf.AuthorizeToolCall(ctx, territory.ToolCall{ToolName: "read_file", Paths: []string{"/tmp/x"}}); !errors.Is(err, ErrToolForbidden) {
		t.Errorf("nil AuthorizeToolCall err = %v, want ErrToolForbidden", err)
	}
	if err := enf.AuthorizeAction("handoff.submit"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("nil AuthorizeAction err = %v, want ErrActionForbidden", err)
	}
	if err := enf.AuthorizeSubagent(1, "gemini-helium-medium"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("nil AuthorizeSubagent err = %v, want ErrActionForbidden", err)
	}
}

func TestEnforcerConcurrentRaceFree(t *testing.T) {
	ws := setupEnforcerWorkspace(t)
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: ws,
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatal(err)
	}
	enf, err := NewEnforcer(compiled)
	if err != nil {
		t.Fatal(err)
	}

	backendFile := filepath.Join(ws, ".worktrees", "CO-012", "internal", "charter", "a.go")
	frontendFile := filepath.Join(ws, ".worktrees", "CO-012", "web", "app.tsx")
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if err := enf.AuthorizePath(ctx, acp.FileOpWrite, backendFile); err != nil {
					t.Errorf("g%d/%d backend write: %v", id, j, err)
				}
				if err := enf.AuthorizePath(ctx, acp.FileOpWrite, frontendFile); !errors.Is(err, territory.ErrTerritoryDenied) {
					t.Errorf("g%d/%d frontend write err = %v", id, j, err)
				}
				if err := enf.AuthorizeTool("read_file"); err != nil {
					t.Errorf("g%d/%d read_file: %v", id, j, err)
				}
				if err := enf.AuthorizeAction("pr.merge"); !errors.Is(err, ErrActionForbidden) {
					t.Errorf("g%d/%d pr.merge err = %v", id, j, err)
				}
				if err := enf.AuthorizeSubagent(1, "gemini-helium-medium"); err != nil {
					t.Errorf("g%d/%d subagent: %v", id, j, err)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestLegacyKiroTemplatesRejectedByStrictAntigravityCatalog(t *testing.T) {
	// Verify the three Kiro template manifests cited by CO-012 cannot slip
	// legacy tool names or non-agy model slugs past internal/charter.
	repoRoot := filepath.Join("..", "..")
	templates := []string{
		"cmd/kairon/templates/kiro/agents/documenter.json",
		"cmd/kairon/templates/kiro/agents/planner.json",
		"cmd/kairon/templates/kiro/agents/planner-automated.json",
	}
	for _, rel := range templates {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		var legacy struct {
			Name  string   `json:"name"`
			Tools []string `json:"tools"`
			Model string   `json:"model"`
		}
		if err := json.Unmarshal(data, &legacy); err != nil {
			t.Fatalf("unmarshal %s: %v", rel, err)
		}
		if IsValidModel(legacy.Model) {
			t.Errorf("%s legacy model %q should not be accepted as a valid agy slug", rel, legacy.Model)
		}
		for _, tool := range legacy.Tools {
			if IsValidTool(tool) {
				t.Errorf("%s legacy Kiro tool %q should not be accepted as an Antigravity tool", rel, tool)
			}
		}
	}
}

func TestEnforcerEnforcesDenyPermissionsOnlyRulesAndRejectsUnknownActions(t *testing.T) {
	ws := setupEnforcerWorkspace(t)
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	// Add a deny_permissions-only forbidden rule (no forbidden_globs, forbid_tools, or deny_actions).
	c.Forbidden = append(c.Forbidden,
		ForbiddenRule{
			ID:              "deny-internal-secret",
			Description:     "Never write internal/secret files via deny_permissions only.",
			DenyPermissions: []string{"write_file(internal/secret/**)"},
		},
		ForbiddenRule{
			ID:              "deny-git-push-force",
			Description:     "Never force push.",
			DenyPermissions: []string{"command(git push --force)"},
		},
	)
	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: ws,
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	enf, err := NewEnforcer(compiled)
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}

	ctx := context.Background()
	secretFile := filepath.Join(ws, ".worktrees", "CO-012", "internal", "secret", "key.go")
	if err := enf.AuthorizePath(ctx, acp.FileOpWrite, secretFile); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizePath(deny_permissions write) err = %v, want ErrActionForbidden", err)
	}
	// Read is not denied by write_file(internal/secret/**).
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, secretFile); err != nil {
		t.Errorf("AuthorizePath(read secret) unexpected err: %v", err)
	}
	// Case-folded check: deny_permissions matching itself is always case-insensitive
	// (even on case-sensitive Linux where PathAuthorizer may also reject the path).
	secretUpper := filepath.Join(ws, ".worktrees", "CO-012", "INTERNAL", "SECRET", "key.go")
	if err := enf.AuthorizePath(ctx, acp.FileOpWrite, secretUpper); err == nil {
		t.Errorf("AuthorizePath(deny_permissions case-folded) unexpectedly succeeded")
	}
	if _, denied := enf.matchDeniedPathPermission(acp.FileOpWrite, secretUpper); !denied {
		t.Errorf("matchDeniedPathPermission(case-folded %q) = false, want true", secretUpper)
	}

	// Command permission checks.
	if err := enf.AuthorizePermission("command(git merge)"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizePermission(command(git merge)) err = %v, want ErrActionForbidden", err)
	}
	if err := enf.AuthorizePermission("command(git push --force origin main)"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizePermission(git push --force origin main) err = %v, want ErrActionForbidden", err)
	}
	if err := enf.AuthorizePermission("command(go test ./...)"); err != nil {
		t.Errorf("AuthorizePermission(go test ./...) unexpected err: %v", err)
	}

	// Unknown governance action must fail closed.
	if err := enf.AuthorizeAction("pr.merg"); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizeAction(pr.merg) err = %v, want ErrActionForbidden", err)
	}
}

func TestRound4EnforcerDenyPermissionsAndToolMapping(t *testing.T) {
	realWS := t.TempDir()
	// Create symlinked workspace root to test NewEnforcer canonicalization.
	symRootParent := t.TempDir()
	symWS := filepath.Join(symRootParent, "ws-link")
	if err := os.Symlink(realWS, symWS); err != nil {
		t.Fatalf("symlink workspace root: %v", err)
	}

	for _, rel := range []string{
		".office/desks/backend-lead/secrets/token.txt",
		".office/handoff/CO-012/secrets/token.txt",
		".worktrees/CO-012/internal/secret/key.go",
		".worktrees/CO-012/internal/ok.go",
		".worktrees/CO-012/secrets/key",
	} {
		full := filepath.Join(realWS, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// In-worktree symlink: internal/alias -> internal/secret
	aliasLink := filepath.Join(realWS, ".worktrees", "CO-012", "internal", "alias")
	if err := os.Symlink(filepath.Join(realWS, ".worktrees", "CO-012", "internal", "secret"), aliasLink); err != nil {
		t.Fatalf("symlink internal/alias: %v", err)
	}

	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatalf("ParseCharter: %v", err)
	}
	c.Tools = append(c.Tools, "search_web")
	var keptForbidden []ForbiddenRule
	for _, fr := range c.Forbidden {
		if fr.ID != "no-web-search" {
			keptForbidden = append(keptForbidden, fr)
		}
	}
	c.Forbidden = append(keptForbidden, ForbiddenRule{
		ID:          "r4-deny-rules",
		Description: "Round 4 deny permissions test rules.",
		DenyPermissions: []string{
			"write_file(internal/secret/**)",
			"read_file(secrets/**)",
			"command(git merge)",
			"unsandboxed(*)",
			"read_url(https://internal.example)",
			"execute_url(*)",
		},
	})

	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: symWS,
		SeatID:        "backend-lead",
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	enf, err := NewEnforcer(compiled)
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}
	ctx := context.Background()

	// Finding 1a: Symlink inside worktree must not bypass write_file(internal/secret/**).
	if err := enf.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(symWS, ".worktrees", "CO-012", "internal", "alias", "key.go")); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizePath(symlink internal/alias/key.go) err = %v, want ErrActionForbidden", err)
	}

	// Finding 1d: Desk and handoff relative subRel stripping for deny_permissions.
	deskSecret := filepath.Join(realWS, ".office", "desks", "backend-lead", "secrets", "token.txt")
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, deskSecret); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizePath(desk secrets/token.txt) err = %v, want ErrActionForbidden", err)
	}
	handoffSecret := filepath.Join(realWS, ".office", "handoff", "CO-012", "secrets", "token.txt")
	if err := enf.AuthorizePath(ctx, acp.FileOpRead, handoffSecret); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizePath(handoff secrets/token.txt) err = %v, want ErrActionForbidden", err)
	}

	// Finding 1b: AuthorizePermission must normalize/resolve file targets.
	for _, bypass := range []string{
		"read_file(internal/../secrets/key)",
		"read_file(./secrets/key)",
		"read_file(.worktrees/CO-012/secrets/key)",
		"read_file(" + filepath.ToSlash(filepath.Join(realWS, ".worktrees", "CO-012", "secrets", "key")) + ")",
		"read_file(" + filepath.ToSlash(filepath.Join(symWS, ".worktrees", "CO-012", "secrets", "key")) + ")",
		"write_file(internal/alias/key.go)",
	} {
		if err := enf.AuthorizePermission(bypass); !errors.Is(err, ErrActionForbidden) {
			t.Errorf("AuthorizePermission(%q) err = %v, want ErrActionForbidden", bypass, err)
		}
	}

	// Finding 1c: Command normalization and shell separator splitting.
	for _, cmd := range []string{
		"command(git  merge x)",
		"command(git\tmerge x)",
		"command(git merge;ls)",
		"command(cd x && git merge y)",
		"command(true || git merge y)",
		"command(echo hi | git merge y)",
	} {
		if err := enf.AuthorizePermission(cmd); !errors.Is(err, ErrActionForbidden) {
			t.Errorf("AuthorizePermission(%q) err = %v, want ErrActionForbidden", cmd, err)
		}
	}
	// Non-matching command prefix must stay allowed.
	if err := enf.AuthorizePermission("command(git merge-base HEAD main)"); err != nil {
		t.Errorf("AuthorizePermission(git merge-base) unexpected err: %v", err)
	}

	// Finding 1c: URL boundary matching.
	for _, u := range []string{
		"read_url(https://internal.example)",
		"read_url(https://internal.example/admin)",
		"read_url(https://internal.example?foo=1)",
		"read_url(https://internal.example#frag)",
		"read_url(https://internal.example:8443/api)",
	} {
		if err := enf.AuthorizePermission(u); !errors.Is(err, ErrActionForbidden) {
			t.Errorf("AuthorizePermission(%q) err = %v, want ErrActionForbidden", u, err)
		}
	}
	if err := enf.AuthorizePermission("read_url(https://internal.example.evil.com/admin)"); err != nil {
		t.Errorf("AuthorizePermission(evil subdomain lookalike) unexpected err: %v", err)
	}

	// Finding 4: Over-denial in tool mapping.
	if err := enf.AuthorizeTool("run_command"); err != nil {
		t.Errorf("AuthorizeTool(run_command) with only unsandboxed(*) denied: unexpected err %v", err)
	}
	if err := enf.AuthorizeTool("search_web"); err != nil {
		t.Errorf("AuthorizeTool(search_web) with only execute_url(*) denied: unexpected err %v", err)
	}
}

func TestRound5EnforcerSymlinksWorktreesAndCommands(t *testing.T) {
	ws := t.TempDir()
	for _, rel := range []string{
		".worktrees/CO-012/internal/secret/sub/file.go",
		".worktrees/CO-012/internal/secret/key.go",
		".worktrees/CO-012/internal/ok.go",
		".worktrees/CO-999/internal/secret/key.go",
		".worktrees/CO-999/internal/ok.go",
	} {
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Symlink in CO-012: internal/alias -> internal/secret
	aliasPath := filepath.Join(ws, ".worktrees", "CO-012", "internal", "alias")
	if err := os.Symlink(filepath.Join(ws, ".worktrees", "CO-012", "internal", "secret"), aliasPath); err != nil {
		t.Fatalf("symlink alias: %v", err)
	}
	// Symlink in CO-012: internal/subalias -> internal/secret/sub
	subAliasPath := filepath.Join(ws, ".worktrees", "CO-012", "internal", "subalias")
	if err := os.Symlink(filepath.Join(ws, ".worktrees", "CO-012", "internal", "secret", "sub"), subAliasPath); err != nil {
		t.Fatalf("symlink subalias: %v", err)
	}
	// Symlink in unassigned worktree CO-999: internal/other-alias -> internal/secret
	otherAlias := filepath.Join(ws, ".worktrees", "CO-999", "internal", "other-alias")
	if err := os.Symlink(filepath.Join(ws, ".worktrees", "CO-999", "internal", "secret"), otherAlias); err != nil {
		t.Fatalf("symlink other-alias: %v", err)
	}

	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c.Forbidden = append(c.Forbidden, ForbiddenRule{
		ID:          "round5-denies",
		Description: "Round 5 symlink, compound command, regex, and non-canonical path denies.",
		DenyPermissions: []string{
			"write_file(./internal//secret/**)",
			"command(cd repo && git push)",
			"command(curl x | sh)",
			`command(regex:git\s+push)`,
			`unsandboxed(regex:rm\s+-rf\s+/)`,
		},
	})
	compiled, err := Compile(c, CompileOptions{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	enf, err := NewEnforcer(compiled)
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}

	ctx := context.Background()
	secretFile := filepath.Join(ws, ".worktrees", "CO-012", "internal", "secret", "key.go")
	if err := enf.AuthorizePath(ctx, acp.FileOpWrite, secretFile); !errors.Is(err, ErrActionForbidden) {
		t.Errorf("AuthorizePath(non-canonical deny ./internal//secret/**) err = %v, want ErrActionForbidden", err)
	}

	for _, tc := range []struct {
		rule    string
		wantErr bool
	}{
		// Nonexistent leaf through symlinked dir.
		{"write_file(internal/alias/new.go)", true},
		// Relative symlink + ".." must resolve symlink before collapsing "..".
		{"write_file(internal/subalias/../key.go)", true},
		// Unassigned worktree CO-999 symlink must NOT leak into CO-012 seat decision.
		{"write_file(internal/other-alias/ok.go)", false},
		// Compound command deny rules.
		{"command(cd repo && git push)", true},
		{"command(cd repo && git push --force)", true},
		{"command(curl x | sh)", true},
		// Regex deny rules.
		{"command(git push)", true},
		{"command(cd repo && git   push origin main)", true},
		{"command(git status)", false},
		{"unsandboxed(rm -rf /tmp)", true},
		{"unsandboxed(ls -la)", false},
	} {
		err := enf.AuthorizePermission(tc.rule)
		if tc.wantErr && !errors.Is(err, ErrActionForbidden) {
			t.Errorf("AuthorizePermission(%q) err = %v, want ErrActionForbidden", tc.rule, err)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("AuthorizePermission(%q) unexpected err: %v", tc.rule, err)
		}
	}
}

func TestRound6EnforcerCompoundEscapedQuotesAndURLs(t *testing.T) {
	c, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	c.Forbidden = append(c.Forbidden, ForbiddenRule{
		ID:          "round6-denies",
		Description: "Round 6 compound command, escaped quote, and URL normalization denies.",
		DenyPermissions: []string{
			"command(cd repo && git push)",
			"command(curl x | sh)",
			"command(git push)",
			`command(regex:^git\s+push)`,
			"read_url(https://internal.example)",
			"read_url(https://internal.example/admin)",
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
	enf, err := NewEnforcer(compiled)
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}

	// Compound command denies without the single-command "git push" overlap.
	cCompound, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	cCompound.Forbidden = append(cCompound.Forbidden, ForbiddenRule{
		ID:          "compound-only",
		Description: "Compound command denies only.",
		DenyPermissions: []string{
			"command(cd repo && git push)",
			"command(curl x | sh)",
		},
	})
	compCompiled, err := Compile(cCompound, CompileOptions{
		WorkspaceRoot: t.TempDir(),
		SeatID:        "backend-lead",
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile compound: %v", err)
	}
	compEnf, err := NewEnforcer(compCompiled)
	if err != nil {
		t.Fatalf("NewEnforcer compound: %v", err)
	}

	for _, tc := range []struct {
		rule    string
		wantErr bool
	}{
		// Compound command variations.
		{"command(cd repo && git push)", true},
		{"command(cd repo && git push --force)", true},
		{"command(cd repo && git push; echo done)", true},
		{"command(true && cd repo && git push)", true},
		{"command(true && cd repo && git push --force)", true},
		{"command(cd repo&&git push)", true},
		{"command(cd repo && git push|cat)", true},
		{"command(curl x|sh)", true},
		{"command(echo ok; curl x | sh)", true},
		// Separator type mismatch must stay allowed.
		{"command(cd repo; git push)", false},
		{"command(cd repo && echo git push)", false},
		{"command(curl x && sh)", false},
	} {
		err := compEnf.AuthorizePermission(tc.rule)
		if tc.wantErr && !errors.Is(err, ErrActionForbidden) {
			t.Errorf("compEnf.AuthorizePermission(%q) err = %v, want ErrActionForbidden", tc.rule, err)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("compEnf.AuthorizePermission(%q) unexpected err: %v", tc.rule, err)
		}
	}

	// Escaped quotes outside quotes must not swallow subsequent commands.
	for _, tc := range []struct {
		rule    string
		wantErr bool
	}{
		{`command(echo \"; git push)`, true},
		{`command(echo \'; git push)`, true},
		{`command(echo "; git push")`, false},
		{`command(echo '; git push')`, false},
	} {
		err := enf.AuthorizePermission(tc.rule)
		if tc.wantErr && !errors.Is(err, ErrActionForbidden) {
			t.Errorf("enf.AuthorizePermission(%q) err = %v, want ErrActionForbidden", tc.rule, err)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("enf.AuthorizePermission(%q) unexpected err: %v", tc.rule, err)
		}
	}

	// Start-anchored regex rule must match after escaped quotes.
	cRegex, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	cRegex.Forbidden = append(cRegex.Forbidden, ForbiddenRule{
		ID:              "regex-only",
		Description:     "Start-anchored regex only.",
		DenyPermissions: []string{`command(regex:^git\s+push)`},
	})
	rxCompiled, err := Compile(cRegex, CompileOptions{
		WorkspaceRoot: t.TempDir(),
		SeatID:        "backend-lead",
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile regex: %v", err)
	}
	rxEnf, err := NewEnforcer(rxCompiled)
	if err != nil {
		t.Fatalf("NewEnforcer regex: %v", err)
	}
	for _, cmd := range []string{
		`command(echo \"; git push)`,
		`command(echo \'; git push)`,
	} {
		if err := rxEnf.AuthorizePermission(cmd); !errors.Is(err, ErrActionForbidden) {
			t.Errorf("rxEnf.AuthorizePermission(%q) err = %v, want ErrActionForbidden", cmd, err)
		}
	}

	// URL normalization (userinfo, default port, dot-segments, non-default port, lookalikes).
	for _, tc := range []struct {
		rule    string
		wantErr bool
	}{
		{"read_url(https://user@internal.example/admin)", true},
		{"read_url(https://user:pass@internal.example/)", true},
		{"read_url(https://internal.example:443/admin)", true},
		{"read_url(https://internal.example/public/../admin)", true},
		{"read_url(https://internal.example:8443/api)", true},
		{"read_url(https://internal.example.evil.com/admin)", false},
	} {
		err := enf.AuthorizePermission(tc.rule)
		if tc.wantErr && !errors.Is(err, ErrActionForbidden) {
			t.Errorf("enf.AuthorizePermission(%q) err = %v, want ErrActionForbidden", tc.rule, err)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("enf.AuthorizePermission(%q) unexpected err: %v", tc.rule, err)
		}
	}

	// Path-specific URL deny without base-host rule.
	cPath, err := ParseCharter([]byte(validBackendLeadCharterYAML))
	if err != nil {
		t.Fatal(err)
	}
	cPath.Forbidden = append(cPath.Forbidden, ForbiddenRule{
		ID:              "url-path-only",
		Description:     "Path-scoped URL deny only.",
		DenyPermissions: []string{"read_url(https://internal.example/admin)"},
	})
	pathCompiled, err := Compile(cPath, CompileOptions{
		WorkspaceRoot: t.TempDir(),
		SeatID:        "backend-lead",
		ActiveTickets: []string{"CO-012"},
	})
	if err != nil {
		t.Fatalf("Compile url-path: %v", err)
	}
	pathEnf, err := NewEnforcer(pathCompiled)
	if err != nil {
		t.Fatalf("NewEnforcer url-path: %v", err)
	}
	for _, tc := range []struct {
		rule    string
		wantErr bool
	}{
		{"read_url(https://user@internal.example/admin)", true},
		{"read_url(https://internal.example:443/admin)", true},
		{"read_url(https://internal.example/public/../admin)", true},
		{"read_url(https://internal.example:8443/admin)", true},
		{"read_url(https://internal.example/administrator)", false},
		{"read_url(https://internal.example/public)", false},
		{"read_url(https://internal.example.evil.com/admin)", false},
	} {
		err := pathEnf.AuthorizePermission(tc.rule)
		if tc.wantErr && !errors.Is(err, ErrActionForbidden) {
			t.Errorf("pathEnf.AuthorizePermission(%q) err = %v, want ErrActionForbidden", tc.rule, err)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("pathEnf.AuthorizePermission(%q) unexpected err: %v", tc.rule, err)
		}
	}
}
