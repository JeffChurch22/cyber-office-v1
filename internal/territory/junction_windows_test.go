//go:build windows

package territory

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/jbrinkman/kairon/internal/acp"
)

func createWindowsJunction(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %s %s failed: %v (%s)", linkPath, targetDir, err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func TestWindowsDirectoryJunctionBlocked(t *testing.T) {
	ws, outsideDir := setupOfficeFixture(t)
	ctx := context.Background()
	wtDir := filepath.Join(ws, ".worktrees", "CO-008")
	peerDesk := filepath.Join(ws, ".office", "desks", "frontend-lead")

	junctionOutside := filepath.Join(wtDir, "junction-outside")
	junctionPeer := filepath.Join(wtDir, "junction-peer")
	createWindowsJunction(t, junctionOutside, outsideDir)
	createWindowsJunction(t, junctionPeer, peerDesk)

	lead := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-008"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
	})

	// AuthorizePath rejects reading/writing through junctions to outside or peer desk.
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(junctionOutside, "secret.txt")), false, "read junction-outside")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(junctionOutside, "new.txt")), false, "write junction-outside")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(junctionPeer, "notes.md")), false, "read junction-peer")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(junctionPeer, "notes.md")), false, "write junction-peer")

	// AuthorizeToolCall rejects relative paths traversing junctions.
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
		ToolName: "read_file",
		Cwd:      wtDir,
		Paths:    []string{`junction-outside\secret.txt`},
	}), false, "AuthorizeToolCall read junction-outside")
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
		ToolName: "write_file",
		Cwd:      wtDir,
		Paths:    []string{`junction-outside\new.txt`},
	}), false, "AuthorizeToolCall write junction-outside")

	// ACP client ReadTextFile and WriteTextFile block junction access end-to-end.
	client := acp.NewKiroClient(lead, nil)
	if _, err := client.ReadTextFile(ctx, sdk.ReadTextFileRequest{
		Path: filepath.Join(junctionOutside, "secret.txt"),
	}); !errors.Is(err, acp.ErrPathDenied) {
		t.Fatalf("ReadTextFile(junction) err = %v, want acp.ErrPathDenied", err)
	}
	if _, err := client.WriteTextFile(ctx, sdk.WriteTextFileRequest{
		Path:    filepath.Join(junctionOutside, "pwn.txt"),
		Content: "escaped",
	}); !errors.Is(err, acp.ErrPathDenied) {
		t.Fatalf("WriteTextFile(junction) err = %v, want acp.ErrPathDenied", err)
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "pwn.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("write through junction created outside file")
	}

	// OpenRootFor rejects an ancestor junction replacing .office\handoff.
	escapedTicketDir := filepath.Join(outsideDir, "CO-008")
	if err := os.MkdirAll(escapedTicketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(escapedTicketDir, "secret.txt"), []byte("ESCAPED"), 0o644); err != nil {
		t.Fatal(err)
	}
	handoffRoot := filepath.Join(ws, ".office", "handoff")
	if err := os.RemoveAll(handoffRoot); err != nil {
		t.Fatal(err)
	}
	createWindowsJunction(t, handoffRoot, outsideDir)

	root, rel, err := lead.OpenRootFor(filepath.Join(handoffRoot, "CO-008", "secret.txt"))
	if root != nil {
		_ = root.Close()
		t.Fatalf("OpenRootFor unexpectedly succeeded with root=%q rel=%q", root.Name(), rel)
	}
	assertDenied(t, err, false, "OpenRootFor ancestor junction outside workspace")
}
