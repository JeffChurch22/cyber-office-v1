//go:build !windows

package handoff

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func defaultProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func setCommandProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killCommandGroup(cmd) }
}

func killCommandGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func cleanupCommandGroupAfterRun(cmd *exec.Cmd, runErr error) error {
	// Only signal the process group after cmd.Run returns when WaitDelay
	// expired (a descendant is still holding stdio pipes open and pinning
	// the pgid). Avoid signaling after clean exits to prevent hitting a
	// recycled pgid.
	if !errors.Is(runErr, exec.ErrWaitDelay) {
		return nil
	}
	return killCommandGroup(cmd)
}

func tryLockFileExclusive(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
