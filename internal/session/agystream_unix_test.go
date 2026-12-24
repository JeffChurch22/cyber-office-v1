//go:build unix

package session

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func handleEscapedDescendant(convID, recDir string, exitOnTurn bool) bool {
	emitJSON(map[string]any{
		"event":           "init",
		"conversation_id": convID,
		"init":            map[string]any{"cwd": mustGetwd()},
	})

	if exitOnTurn {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && strings.TrimSpace(line) == "" {
			return false
		}
	}

	child := exec.Command(os.Args[0], "-test.run=TestHelperProcess", "--")
	child.Env = append(os.Environ(),
		"GO_WANT_AGY_STREAM_HELPER=1",
		"AGY_HELPER_MODE=escaped_holder",
	)
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		return false
	}
	if recDir != "" {
		_ = os.WriteFile(filepath.Join(recDir, "grandchild.pid"), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
	}
	if exitOnTurn {
		return true
	}
	time.Sleep(30 * time.Second)
	return true
}

func cleanupGrandchild(t *testing.T, recDir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(recDir, "grandchild.pid"))
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err == nil && pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func isZombie(pid int) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	s := string(b)
	idx := strings.LastIndex(s, ") ")
	if idx < 0 || idx+2 >= len(s) {
		return false
	}
	return s[idx+2] == 'Z'
}

func TestAgyStreamEscapedDescendantDoesNotHangCloseOrSendTurn(t *testing.T) {
	t.Run("close_bounded_with_escaped_descendant", func(t *testing.T) {
		recDir := installFakeAgyStream(t, "escaped_descendant")
		t.Cleanup(func() { cleanupGrandchild(t, recDir) })

		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
			GracefulCloseTimeout: 150 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}

		// Wait until grandchild PID file exists so the escapee holds stdout/stderr.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(recDir, "grandchild.pid")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := os.Stat(filepath.Join(recDir, "grandchild.pid")); err != nil {
			t.Fatalf("grandchild did not start: %v", err)
		}

		start := time.Now()
		_ = sess.Close(context.Background())
		if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
			t.Fatalf("Close hung with escaped descendant: %v", elapsed)
		}
	})

	t.Run("leader_exit_reaped_and_sendturn_unblocks", func(t *testing.T) {
		recDir := installFakeAgyStream(t, "escaped_descendant_exit_on_turn")
		t.Cleanup(func() { cleanupGrandchild(t, recDir) })

		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
			GracefulCloseTimeout: 150 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		leaderPID := sess.cmd.Process.Pid
		defer sess.Close(context.Background())

		turnCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		start := time.Now()
		_, err = sess.SendTurn(turnCtx, "trigger exit")
		elapsed := time.Since(start)

		if elapsed > 3*time.Second {
			t.Fatalf("SendTurn waited too long after leader exit: %v (err=%v)", elapsed, err)
		}
		if !errors.Is(err, ErrStreamClosed) {
			t.Fatalf("err=%v, want ErrStreamClosed", err)
		}
		if isZombie(leaderPID) {
			t.Fatalf("leader PID %d left as zombie after exit", leaderPID)
		}
	})
}
