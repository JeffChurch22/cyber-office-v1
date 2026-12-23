//go:build !unix

package inference

import (
	"errors"
	"os"
	"os/exec"
)

const stateOpenNoFollow = 0

// setProcessGroup is a no-op where process groups are not available; the
// default exec.CommandContext cancellation kills only the direct child.
func setProcessGroup(cmd *exec.Cmd) {}

func killProcessGroupID(pid int) {}

func fallbackAgyConversationStateDir() (string, error) {
	return "", errors.New("agy backend: cannot determine per-user cache directory")
}

func checkSafeStateOwnerAndPerm(fi os.FileInfo, label string, isDir bool) error {
	return nil
}
