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
