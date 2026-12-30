package handoff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jbrinkman/kairon/internal/store"
)

func TestMergeIfApproved_CanceledBeforeStartPreservesStagedEdits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash script stub test runs on Linux/macOS")
	}
	ctx := context.Background()
	f := newHandoffFixture(t)

	baseSHA := f.commitFile(f.local, "shared.txt", "base\n", "base shared file")
	f.git(f.local, "push", "origin", "main")

	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	headSHA := f.commitFile(wt.Path, "shared.txt", "branch version\n", "branch edit")

	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "true",
		StagedArtifactOrURL: "https://example.invalid/pr/45",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-r12-cancel-staged",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        headSHA,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "ok",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Simulate another actor staging an edit after checkRepoRootClean, then
	// canceling the merge before `git merge` ever starts (no MERGE_HEAD).
	scriptsDir := t.TempDir()
	rawCreate, err := os.ReadFile(filepath.Join(f.scriptsDir, "worktree-create.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "worktree-create.sh"), rawCreate, 0o755); err != nil {
		t.Fatal(err)
	}
	readyFile := filepath.Join(t.TempDir(), "staged-ready")
	stubMerge := "#!/bin/bash\nset -euo pipefail\nprintf 'concurrent staged edit\\n' > shared.txt\ngit add shared.txt\nprintf 'ready\\n' > \"$READY_FILE\"\nsleep 30\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "worktree-merge.sh"), []byte(stubMerge), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        scriptsDir,
		DefaultBaseBranch: "main",
		Env:               append(append([]string{}, f.env...), "READY_FILE="+readyFile),
	})
	if err != nil {
		t.Fatal(err)
	}

	mergeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, mergeErr := svc.MergeIfApproved(mergeCtx, "CO-009")
		done <- mergeErr
	}()

	watchdog := time.NewTimer(10 * time.Second)
	defer watchdog.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
waitReady:
	for {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			cancel()
			break waitReady
		}
		select {
		case earlyErr := <-done:
			t.Fatalf("MergeIfApproved exited before staged edit was ready: %v", earlyErr)
		case <-watchdog.C:
			cancel()
			t.Fatal("timed out waiting for stub merge script to stage concurrent edit")
		case <-ticker.C:
		}
	}

	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for canceled MergeIfApproved to return")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if !strings.Contains(err.Error(), "manual recovery") {
		t.Fatalf("expected manual recovery notice when dirty tree has no MERGE_HEAD, got: %v", err)
	}

	got, readErr := os.ReadFile(filepath.Join(f.local, "shared.txt"))
	if readErr != nil {
		t.Fatalf("expected concurrent staged file to survive cancel: %v", readErr)
	}
	if string(got) != "concurrent staged edit\n" {
		t.Fatalf("concurrent staged file was overwritten/wiped: %q", string(got))
	}
	statusOut, _, statusErr := f.svc.runGit(ctx, f.local, nil, "status", "--porcelain", "--untracked-files=no")
	if statusErr != nil {
		t.Fatalf("git status: %v", statusErr)
	}
	if !strings.Contains(statusOut, "M  shared.txt") {
		t.Fatalf("expected shared.txt to remain staged, got:\n%s", statusOut)
	}
}

func TestWorktreeCreate_ListFailureDoesNotDeleteBranch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash worktree list failure test runs on Linux/macOS")
	}
	bashPath := resolveBashForTest(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath git: %v", err)
	}
	f := newHandoffFixture(t)
	scriptPath := filepath.Join(f.scriptsDir, "worktree-create.sh")

	// Create worktree and branch spec/list-fail at a distinct commit.
	cmd := exec.Command(bashPath, scriptPath, "list-fail")
	cmd.Dir = f.local
	cmd.Env = f.env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("initial worktree-create.sh failed: %v", err)
	}
	wtPath := strings.TrimSuffix(string(out), "\n")
	origSHA := f.commitFile(wtPath, "keep.txt", "branch commit\n", "branch commit")

	// Wrap git so `git worktree list --porcelain -z` fails (simulating Git < 2.36 or I/O error).
	binDir := t.TempDir()
	wrapper := "#!/bin/bash\nif [ \"${1:-}\" = \"worktree\" ] && [ \"${2:-}\" = \"list\" ]; then\n\techo \"error: unknown switch 'z'\" >&2\n\texit 129\nfi\nexec \"$REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	env := make([]string, 0, len(f.env)+2)
	for _, kv := range f.env {
		if strings.HasPrefix(kv, "PATH=") {
			env = append(env, "PATH="+binDir+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
		} else {
			env = append(env, kv)
		}
	}
	env = append(env, "REAL_GIT="+realGit)

	rerun := exec.Command(bashPath, scriptPath, "list-fail")
	rerun.Dir = f.local
	rerun.Env = env
	combined, err := rerun.CombinedOutput()
	if err == nil {
		t.Fatalf("expected worktree-create.sh to fail when git worktree list fails, output=%s", string(combined))
	}
	if !strings.Contains(string(combined), "Failed to list registered Git worktrees") {
		t.Fatalf("expected explicit worktree list failure message, got: %s", string(combined))
	}

	gotSHA := strings.TrimSpace(f.git(f.local, "rev-parse", "--verify", "refs/heads/spec/list-fail^{commit}"))
	if gotSHA != origSHA {
		t.Fatalf("branch spec/list-fail moved/deleted on worktree list failure: got %s, want %s", gotSHA, origSHA)
	}
}

func TestMergeIfApproved_BranchRevParseRespectsCanceledCtx(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash git wrapper test runs on Linux/macOS")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath git: %v", err)
	}
	ctx := context.Background()
	f := newHandoffFixture(t)

	baseSHA := f.commitFile(f.local, "a.txt", "base\n", "base")
	f.git(f.local, "push", "origin", "main")
	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	headSHA := f.commitFile(wt.Path, "a.txt", "branch\n", "branch")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "true",
		StagedArtifactOrURL: "https://example.invalid/pr/45",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-r12-revparse-cancel",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        headSHA,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "ok",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Delay specifically on `git rev-parse --verify --quiet refs/heads/spec/CO-009^{commit}`
	// so the caller context expires during the branch check at service.go:1416.
	binDir := t.TempDir()
	readyFile := filepath.Join(t.TempDir(), "revparse-ready")
	wrapper := "#!/bin/bash\nif [ \"${1:-}\" = \"rev-parse\" ] && [ \"${4:-}\" = \"refs/heads/spec/CO-009^{commit}\" ]; then\n\tprintf 'ready\\n' > \"$READY_FILE\"\n\tsleep 5\n\texit 1\nfi\nexec \"$REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	env := make([]string, 0, len(f.env)+2)
	for _, kv := range f.env {
		if strings.HasPrefix(kv, "PATH=") {
			env = append(env, "PATH="+binDir+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
		} else {
			env = append(env, kv)
		}
	}
	env = append(env, "REAL_GIT="+realGit, "READY_FILE="+readyFile)

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               env,
	})
	if err != nil {
		t.Fatal(err)
	}

	mergeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, mergeErr := svc.MergeIfApproved(mergeCtx, "CO-009")
		done <- mergeErr
	}()

	watchdog := time.NewTimer(10 * time.Second)
	defer watchdog.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
waitReady:
	for {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			cancel()
			break waitReady
		}
		select {
		case earlyErr := <-done:
			t.Fatalf("MergeIfApproved exited before rev-parse check: %v", earlyErr)
		case <-watchdog.C:
			cancel()
			t.Fatal("timed out waiting for rev-parse wrapper")
		case <-ticker.C:
		}
	}

	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for canceled MergeIfApproved to return")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if errors.Is(err, ErrWorktreeNotFound) {
		t.Fatalf("expected cancel error, not ErrWorktreeNotFound: %v", err)
	}
}
