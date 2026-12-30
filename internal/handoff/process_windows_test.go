//go:build windows

package handoff

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestWindowsProcessAlive_FailSafeOnInconclusiveChecks(t *testing.T) {
	noopClose := func(syscall.Handle) error { return nil }

	t.Run("invalid pid returns false", func(t *testing.T) {
		if windowsProcessAlive(0, nil, nil, nil) {
			t.Fatalf("expected false for pid 0")
		}
	})

	t.Run("ERROR_ACCESS_DENIED treated as alive", func(t *testing.T) {
		alive := windowsProcessAlive(
			1234,
			func(uint32) (syscall.Handle, error) { return 0, syscall.ERROR_ACCESS_DENIED },
			noopClose,
			nil,
		)
		if !alive {
			t.Fatalf("expected ERROR_ACCESS_DENIED to fail safe as alive")
		}
	})

	t.Run("GetExitCodeProcess error treated as alive", func(t *testing.T) {
		alive := windowsProcessAlive(
			1234,
			func(uint32) (syscall.Handle, error) { return syscall.Handle(42), nil },
			noopClose,
			func(syscall.Handle) (uint32, error) { return 0, errors.New("inconclusive exit code query") },
		)
		if !alive {
			t.Fatalf("expected GetExitCodeProcess error to fail safe as alive")
		}
	})

	t.Run("STILL_ACTIVE treated as alive", func(t *testing.T) {
		alive := windowsProcessAlive(
			1234,
			func(uint32) (syscall.Handle, error) { return syscall.Handle(42), nil },
			noopClose,
			func(syscall.Handle) (uint32, error) { return winStillActive, nil },
		)
		if !alive {
			t.Fatalf("expected STILL_ACTIVE to return true")
		}
	})

	t.Run("exited code 0 treated as dead", func(t *testing.T) {
		alive := windowsProcessAlive(
			1234,
			func(uint32) (syscall.Handle, error) { return syscall.Handle(42), nil },
			noopClose,
			func(syscall.Handle) (uint32, error) { return 0, nil },
		)
		if alive {
			t.Fatalf("expected exit code 0 to return false")
		}
	})
}

func TestCleanupCommandGroupAfterRun_NoOpOnWindows(t *testing.T) {
	// Even with a non-nil Process PID and ErrWaitDelay, Windows must never
	// issue post-run taskkill against a potentially recycled PID.
	cmd := &exec.Cmd{Process: &os.Process{Pid: 999999}}
	if err := cleanupCommandGroupAfterRun(cmd, exec.ErrWaitDelay); err != nil {
		t.Fatalf("expected nil from cleanupCommandGroupAfterRun on Windows, got %v", err)
	}
}
