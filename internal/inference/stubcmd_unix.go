//go:build unix

package inference

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

const stateOpenNoFollow = syscall.O_NOFOLLOW

// setProcessGroup runs cmd in its own process group and makes context
// cancellation kill the whole group. Without this, killing only the `sh -c`
// parent leaves children such as `sleep 3` alive and holding the output
// pipes, so Wait would block until they exit on their own.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Negative pid addresses the process group (pgid == pid with Setpgid).
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// killProcessGroupID sends SIGKILL to the process group leader pid's group.
// Calling this with the captured immutable PID avoids racing with cmd.Wait on
// cmd.Process and ensures descendants are reaped even if the leader exited.
func killProcessGroupID(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func fallbackAgyConversationStateDir() (string, error) {
	return filepath.Join(os.TempDir(), fmt.Sprintf("kairon-agy-conversations-%d", os.Getuid())), nil
}

func checkSafeStateOwnerAndPerm(fi os.FileInfo, label string, isDir bool) error {
	kind := "file"
	if isDir {
		kind = "directory"
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if int(st.Uid) != os.Getuid() {
			return fmt.Errorf("agy conversation state %s %q is owned by uid %d (want %d)", kind, label, st.Uid, os.Getuid())
		}
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("agy conversation state %s %q has unsafe permissions %04o (group/other access prohibited)", kind, label, perm)
	}
	return nil
}
