//go:build windows

package handoff

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	winProcessQueryLimitedInformation = 0x1000
	winStillActive                    = 259
)

func defaultProcessAlive(pid int) bool {
	return windowsProcessAlive(
		pid,
		func(p uint32) (syscall.Handle, error) {
			return syscall.OpenProcess(winProcessQueryLimitedInformation, false, p)
		},
		syscall.CloseHandle,
		func(h syscall.Handle) (uint32, error) {
			var code uint32
			err := syscall.GetExitCodeProcess(h, &code)
			return code, err
		},
	)
}

func windowsProcessAlive(
	pid int,
	openFn func(uint32) (syscall.Handle, error),
	closeFn func(syscall.Handle) error,
	exitCodeFn func(syscall.Handle) (uint32, error),
) bool {
	if pid <= 0 {
		return false
	}
	h, err := openFn(uint32(pid))
	if err != nil {
		// Mirror Unix EPERM: access denied indicates a live process owned by
		// another/elevated security context, so fail safe and treat as alive.
		return errors.Is(err, syscall.ERROR_ACCESS_DENIED)
	}
	defer closeFn(h)

	code, err := exitCodeFn(h)
	if err != nil {
		// Inconclusive liveness check on an open handle: fail safe and treat
		// as alive so an active QA worktree is never reaped prematurely.
		return true
	}
	return code == winStillActive
}

func setCommandProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error { return killCommandGroup(cmd) }
}

func killCommandGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	// Kill the entire process tree on Windows so child hooks/subprocesses
	// cannot outlive cancellation or keep stdout/stderr pipes open.
	killErr := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	if killErr != nil {
		return cmd.Process.Kill()
	}
	return nil
}

func cleanupCommandGroupAfterRun(_ *exec.Cmd, _ error) error {
	// Do not call taskkill /T /F /PID after cmd.Run() returns on Windows:
	// once the leader exits, Windows may recycle its PID immediately and
	// /T cannot reach orphaned children anyway. cmd.Cancel handles live runs.
	return nil
}

func tryLockFileExclusive(f *os.File) (bool, error) {
	var ov windows.Overlapped
	err := windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&ov,
	)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return false, err
}

func unlockFile(f *os.File) error {
	var ov windows.Overlapped
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
}
