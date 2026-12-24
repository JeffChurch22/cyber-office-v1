//go:build unix

package acp

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

func TestWriteTextFilePreservesModeUnderUmask(t *testing.T) {
	oldUmask := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(oldUmask) })

	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(existing, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(existing, 0o660); err != nil {
		t.Fatal(err)
	}

	auth, err := NewRootPathAuthorizer(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConnectionConfig()
	cfg.Cwd = dir
	cfg.PathAuthorizer = auth
	c := NewClient(cfg)

	if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{
		Path:    existing,
		Content: "updated",
	}); err != nil {
		t.Fatalf("WriteTextFile overwrite: %v", err)
	}
	info, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o660 {
		t.Fatalf("overwritten file mode = %o, want 0660 preserved under umask 0077", got)
	}

	created := filepath.Join(dir, "created.txt")
	if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{
		Path:    created,
		Content: "new",
	}); err != nil {
		t.Fatalf("WriteTextFile create: %v", err)
	}
	newInfo, err := os.Stat(created)
	if err != nil {
		t.Fatal(err)
	}
	if got := newInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("new file mode = %o, want 0600 filtered by umask 0077", got)
	}
}
