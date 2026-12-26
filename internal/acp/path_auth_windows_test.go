//go:build windows

package acp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

func TestFileOperationsBlockWindowsDirectoryJunction(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	junction := filepath.Join(allowed, "junction-outside")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junction) })

	auth, err := NewRootPathAuthorizer(allowed)
	if err != nil {
		t.Fatalf("NewRootPathAuthorizer: %v", err)
	}
	cfg := DefaultConnectionConfig()
	cfg.Cwd = allowed
	cfg.PathAuthorizer = auth
	c := NewClient(cfg)

	if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
		Path: filepath.Join(junction, "secret.txt"),
	}); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("ReadTextFile(junction) err = %v, want ErrPathDenied", err)
	}

	victim := filepath.Join(junction, "new.txt")
	if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{
		Path:    victim,
		Content: "pwn",
	}); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("WriteTextFile(junction) err = %v, want ErrPathDenied", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("write through junction created outside file")
	}
}
