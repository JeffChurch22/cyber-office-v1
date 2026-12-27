//go:build windows

package handoff

import (
	"errors"
	"syscall"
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
