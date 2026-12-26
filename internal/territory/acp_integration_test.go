package territory

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/jbrinkman/kairon/internal/acp"
)

func TestACPClientUsesTerritoryAuthorizer(t *testing.T) {
	ws, outsideDir := setupOfficeFixture(t)
	ctx := context.Background()

	backendNote := filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")
	handoffYAML := filepath.Join(ws, ".office", "handoff", "CO-099", "handoff.yaml")

	// Boss can read backend-lead's desk, but writing fails via real ACP WriteTextFile.
	bossAuth := mustAuth(t, Policy{WorkspaceRoot: ws, SeatID: "boss", Role: RoleBoss})
	bossClient := acp.NewKiroClient(bossAuth, nil)

	resp, err := bossClient.ReadTextFile(ctx, sdk.ReadTextFileRequest{Path: backendNote})
	if err != nil {
		t.Fatalf("boss ReadTextFile backend desk: %v", err)
	}
	if resp.Content != "backend notes" {
		t.Fatalf("boss ReadTextFile content = %q, want %q", resp.Content, "backend notes")
	}
	if _, err := bossClient.WriteTextFile(ctx, sdk.WriteTextFileRequest{
		Path:    backendNote,
		Content: "hijack",
	}); !errors.Is(err, ErrTerritoryDenied) || !errors.Is(err, acp.ErrPathDenied) {
		t.Fatalf("boss WriteTextFile backend desk err = %v, want ErrTerritoryDenied & acp.ErrPathDenied", err)
	}

	// Lead writes a brand-new handoff.yaml (creating missing CO-099 dir via os.OpenRoot);
	// second write is locked with ErrHandoffLocked and leaves original content untouched.
	leadAuth := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-099"},
		ReadGlobs:     []string{"internal/**"},
		WriteGlobs:    []string{"internal/**"},
	})
	leadClient := acp.NewKiroClient(leadAuth, nil)

	// Verify OpenRootFor anchors at deepest existing ancestor (.office/handoff), not workspace root.
	root, rel, err := leadAuth.OpenRootFor(handoffYAML)
	if err != nil {
		t.Fatalf("OpenRootFor(new handoff.yaml): %v", err)
	}
	wantRoot := filepath.Join(ws, ".office", "handoff")
	wantRel := filepath.Join("CO-099", "handoff.yaml")
	gotRoot := root.Name()
	_ = root.Close()
	if gotRoot != wantRoot || rel != wantRel {
		t.Fatalf("OpenRootFor(new handoff.yaml) = (%q, %q), want (%q, %q)", gotRoot, rel, wantRoot, wantRel)
	}

	if _, err := leadClient.WriteTextFile(ctx, sdk.WriteTextFileRequest{
		Path:    handoffYAML,
		Content: "ticket_id: CO-099\nhead_sha: abc123\n",
	}); err != nil {
		t.Fatalf("lead first WriteTextFile handoff.yaml: %v", err)
	}
	if _, err := leadClient.WriteTextFile(ctx, sdk.WriteTextFileRequest{
		Path:    handoffYAML,
		Content: "ticket_id: CO-099\nhead_sha: tampered\n",
	}); !errors.Is(err, ErrHandoffLocked) || !errors.Is(err, ErrTerritoryDenied) || !errors.Is(err, acp.ErrPathDenied) {
		t.Fatalf("lead second WriteTextFile handoff.yaml err = %v, want ErrHandoffLocked", err)
	}
	raw, err := os.ReadFile(handoffYAML)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "ticket_id: CO-099\nhead_sha: abc123\n" {
		t.Fatalf("handoff.yaml was modified: %q", string(raw))
	}

	// QA can read submitted handoff.yaml but cannot read desks or write src/.
	qaAuth := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "qa-1",
		Role:          RoleQAVerifier,
		ActiveTickets: []string{"CO-099"},
	})
	qaClient := acp.NewKiroClient(qaAuth, nil)
	if _, err := qaClient.ReadTextFile(ctx, sdk.ReadTextFileRequest{Path: handoffYAML}); err != nil {
		t.Fatalf("qa ReadTextFile handoff.yaml: %v", err)
	}
	if _, err := qaClient.ReadTextFile(ctx, sdk.ReadTextFileRequest{Path: backendNote}); !errors.Is(err, ErrTerritoryDenied) {
		t.Fatalf("qa ReadTextFile desk err = %v, want ErrTerritoryDenied", err)
	}
	if _, err := qaClient.WriteTextFile(ctx, sdk.WriteTextFileRequest{
		Path:    filepath.Join(ws, "src", "main.go"),
		Content: "tampered",
	}); !errors.Is(err, ErrTerritoryDenied) {
		t.Fatalf("qa WriteTextFile src err = %v, want ErrTerritoryDenied", err)
	}

	if runtime.GOOS != "windows" {
		link := filepath.Join(ws, ".worktrees", "CO-008", "escape-link")
		if err := os.Symlink(filepath.Join(outsideDir, "secret.txt"), link); err != nil {
			t.Fatal(err)
		}
		if _, err := leadClient.ReadTextFile(ctx, sdk.ReadTextFileRequest{Path: link}); !errors.Is(err, ErrTerritoryDenied) {
			t.Fatalf("lead ReadTextFile symlink escape err = %v, want ErrTerritoryDenied", err)
		}
	}
}
