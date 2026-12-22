//go:build unix

package inference

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAgyCLI_TimeoutKillsChild(t *testing.T) {
	rec := installFakeAgy(t, "orphan")
	start := time.Now()
	_, err := newAgy(t).Invoke(context.Background(), Request{
		Role:    RoleAgent,
		Agent:   "backend-lead",
		Prompt:  "p",
		Timeout: 300 * time.Millisecond,
	})
	elapsed := time.Since(start)
	pid := readChildPID(t, rec)

	if elapsed >= timeoutReturnBound {
		t.Errorf("timed-out call took %v, want < %v", elapsed, timeoutReturnBound)
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("errors.Is(err, ErrTimeout) = false; err = %v", err)
	}
	if want := "agy timeout after 300ms"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	waitGone(t, pid)
}

func TestAgyCLI_LeftoverChildNotAFailure(t *testing.T) {
	rec := installFakeAgy(t, "leftover")
	start := time.Now()
	resp, err := newAgy(t).Invoke(context.Background(), Request{
		Role:   RoleAgent,
		Agent:  "backend-lead",
		Prompt: "p",
	})
	elapsed := time.Since(start)
	readChildPID(t, rec)

	if elapsed >= timeoutReturnBound {
		t.Errorf("call took %v, want < %v", elapsed, timeoutReturnBound)
	}
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if resp.Text != "ok" || resp.ConversationID != "conv-leftover" {
		t.Errorf("unexpected resp: %+v", resp)
	}
	if resp.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", resp.ExitCode)
	}
}
