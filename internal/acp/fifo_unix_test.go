//go:build unix

package acp

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
)

func TestFileOperationsRejectFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	auth, err := NewRootPathAuthorizer(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConnectionConfig()
	cfg.Cwd = dir
	cfg.PathAuthorizer = auth
	c := NewClient(cfg)

	assertNoHang := func(name string, fn func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- fn() }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("%s unexpectedly succeeded on FIFO", name)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("%s blocked on FIFO", name)
		}
	}

	assertNoHang("ReadTextFile", func() error {
		_, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: fifo})
		return err
	})
	assertNoHang("WriteTextFile", func() error {
		_, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{Path: fifo, Content: "x"})
		return err
	})
}
