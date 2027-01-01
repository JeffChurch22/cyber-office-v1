//go:build windows

package office

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSuccession_BlocksWindowsDirectoryJunction(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	outsideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("outside secret"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}

	seedDeskFile(t, ws, "backend-lead", "references/ok.md", "ok")
	junctionPath := filepath.Join(ws, ".office", "desks", "backend-lead", "junction-escape")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junctionPath, outsideDir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junctionPath) })

	for _, req := range []SuccessionRequest{
		{SeatID: "backend-lead", Mode: SuccessionInherit, DecisionBy: "ceo"},
		{SeatID: "backend-lead", Mode: SuccessionArchive, DecisionBy: "ceo"},
		{SeatID: "backend-lead", Mode: SuccessionSelective, DecisionBy: "ceo", SelectedFolders: []string{"references"}},
	} {
		if _, err := svc.ExecuteSuccession(ctx, req); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("mode %s with Windows junction err = %v, want ErrUnsafePath", req.Mode, err)
		}
	}

	// Remove junction, archive desk, then plant junction inside archive and confirm Read/List reject it.
	if err := os.Remove(junctionPath); err != nil {
		t.Fatalf("Remove junction: %v", err)
	}
	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(archive): %v", err)
	}
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", res.ArchiveID, "windows junction test"); err != nil {
		t.Fatalf("GrantArchiveRead: %v", err)
	}

	archiveJunction := filepath.Join(ws, filepath.FromSlash(res.ArchivePath), "junction-leak")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", archiveJunction, outsideDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J in archive: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(archiveJunction) })

	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, "junction-leak/secret.txt"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("ReadArchivedFile through junction err = %v, want ErrUnsafePath", err)
	}
	if _, err := svc.ListArchivedFiles(ctx, "backend-lead", res.ArchiveID); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("ListArchivedFiles with junction err = %v, want ErrUnsafePath", err)
	}
}
