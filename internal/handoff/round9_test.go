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

func TestAbortInProgressMerge_CleansMergeHead(t *testing.T) {
	f := newHandoffFixture(t)

	// Create a conflicting branch and start a merge that leaves MERGE_HEAD.
	f.commitFile(f.local, "conflict.txt", "base\n", "base conflict")
	f.git(f.local, "checkout", "-b", "spec/CONFLICT")
	f.commitFile(f.local, "conflict.txt", "branch\n", "branch conflict")
	f.git(f.local, "checkout", "main")
	f.commitFile(f.local, "conflict.txt", "main\n", "main conflict")
	preMergeHead := strings.TrimSpace(f.git(f.local, "rev-parse", "--verify", "HEAD^{commit}"))

	// Ignore expected conflict error from git merge.
	_, _, mergeErr := f.svc.runGit(context.Background(), f.local, nil, "merge", "--no-commit", "--no-ff", "spec/CONFLICT")
	if mergeErr == nil {
		t.Fatal("expected merge conflict")
	}
	if _, _, revErr := f.svc.runGit(context.Background(), f.local, nil, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); revErr != nil {
		t.Fatalf("expected MERGE_HEAD to exist before abort: %v", revErr)
	}

	// Pass an already-canceled context to prove abortInProgressMerge uses a cleanup context.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.svc.abortInProgressMerge(canceledCtx, preMergeHead, true); err != nil {
		t.Fatalf("abortInProgressMerge failed: %v", err)
	}
	if _, _, revErr := f.svc.runGit(context.Background(), f.local, nil, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); revErr == nil {
		t.Fatal("expected MERGE_HEAD to be cleared after abortInProgressMerge")
	}
	if err := f.svc.checkRepoRootClean(context.Background()); err != nil {
		t.Fatalf("expected repo root clean after abortInProgressMerge, got: %v", err)
	}
}

func TestMergeIfApproved_AbortsInProgressMergeOnCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-group cancel test runs on Linux/macOS")
	}
	f := newHandoffFixture(t)
	ctx := context.Background()

	// Seed a file on main that conflicts with the ticket branch.
	baseSHA := f.commitFile(f.local, "conflict.txt", "base\n", "base conflict file")
	f.git(f.local, "push", "origin", "main")

	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	headSHA := f.commitFile(wt.Path, "conflict.txt", "branch\n", "branch conflict change")

	// Advance main with a conflicting edit so git merge --no-commit leaves MERGE_HEAD.
	f.commitFile(f.local, "conflict.txt", "main\n", "main conflict change")

	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/45",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-r9",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        headSHA,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "ok",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Replace worktree-merge.sh in a temp scriptsDir with one that leaves
	// MERGE_HEAD in progress and blocks until killed by ctx cancellation.
	scriptsDir := t.TempDir()
	rawCreate, err := os.ReadFile(filepath.Join(f.scriptsDir, "worktree-create.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "worktree-create.sh"), rawCreate, 0o755); err != nil {
		t.Fatal(err)
	}
	readyDir := filepath.Join(t.TempDir(), "$HANDOFF_QUOTE_PROBE")
	if err := os.MkdirAll(readyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	readyFile := filepath.Join(readyDir, "merge-ready")
	hangingMerge := "#!/bin/bash\nset -u\ngit merge --no-commit --no-ff \"spec/$1\" || true\nif git rev-parse --verify --quiet MERGE_HEAD >/dev/null 2>&1; then\n\tprintf 'ready\\n' > \"$READY_FILE\"\nfi\nsleep 30\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "worktree-merge.sh"), []byte(hangingMerge), 0o755); err != nil {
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
			t.Fatalf("MergeIfApproved exited before MERGE_HEAD was ready: %v", earlyErr)
		case <-watchdog.C:
			cancel()
			t.Fatal("timed out waiting for stub merge script to create MERGE_HEAD")
		case <-ticker.C:
		}
	}

	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for canceled MergeIfApproved to return")
	}
	if err == nil {
		t.Fatal("expected MergeIfApproved to fail on cancel")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}

	if _, _, revErr := f.svc.runGit(ctx, f.local, nil, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); revErr == nil {
		t.Fatal("MERGE_HEAD was left behind after canceled MergeIfApproved")
	}
	if err := f.svc.checkRepoRootClean(ctx); err != nil {
		t.Fatalf("repo root was left dirty after canceled MergeIfApproved: %v", err)
	}
}

func TestWorktreeCreate_SymlinkAndCanonicalizeEdgeCases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink + bash script edge-case test runs on Linux/macOS")
	}
	bashPath := resolveBashForTest(t)
	f := newHandoffFixture(t)
	scriptPath := filepath.Join(f.scriptsDir, "worktree-create.sh")

	// 1. Repeated run with symlinked KAIRON_WORKTREES_DIR=./link must succeed and return physical path.
	realTrees := filepath.Join(f.local, "real-trees")
	if err := os.MkdirAll(realTrees, 0o755); err != nil {
		t.Fatal(err)
	}
	linkTrees := filepath.Join(f.local, "link-trees")
	if err := os.Symlink(realTrees, linkTrees); err != nil {
		t.Fatal(err)
	}
	env := append(append([]string{}, f.env...), "KAIRON_WORKTREES_DIR=./link-trees")

	run := func() (string, error) {
		cmd := exec.Command(bashPath, scriptPath, "sym-spec")
		cmd.Dir = f.local
		cmd.Env = env
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	out1, err := run()
	if err != nil {
		t.Fatalf("first symlinked worktree-create failed: %v", err)
	}
	out2, err := run()
	if err != nil {
		t.Fatalf("second symlinked worktree-create failed (must be idempotent): %v", err)
	}
	realRealTrees, err := filepath.EvalSymlinks(realTrees)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(realRealTrees, "sym-spec")
	if out1 != wantPath || out2 != wantPath {
		t.Fatalf("symlinked worktree-create mismatch: run1=%q run2=%q want=%q", out1, out2, wantPath)
	}

	// 2. Unit-test strip_trailing_slashes + canonicalize_dir directly for all remaining edge cases.
	helperTest := `
set -euo pipefail
source_fn=$(awk '/^strip_trailing_slashes\(\)/,/^SPEC_NAME=/' "$1" | sed '$d')
eval "$source_fn"

# Root / preserved
got=$(strip_trailing_slashes "/")
[ "$got" = "/" ] || { echo "root strip got=<$got>"; exit 1; }
got=$(canonicalize_dir "/")
[ "$got" = "/" ] || { echo "root canon got=<$got>"; exit 1; }

# Missing Windows drive path preserved without leading slash
got=$(canonicalize_dir "C:/foo/bar")
[ "$got" = "C:/foo/bar" ] || { echo "win missing got=<$got>"; exit 1; }
got=$(canonicalize_dir "C:\\foo\\sub\\..\\bar")
[ "$got" = "C:/foo/bar" ] || { echo "win backslash got=<$got>"; exit 1; }

# CDPATH must not hijack or print twice
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/cdpath-root/target" "$tmp/work"
(
  cd "$tmp/work"
  CDPATH="$tmp/cdpath-root"
  got=$(canonicalize_dir "target")
  expected="$(cd "$tmp/work" && pwd -P)/target"
  [ "$got" = "$expected" ] || { echo "CDPATH hijack got=<$got> want=<$expected>"; exit 1; }
)

# Newline in missing dir name preserved
nl=$'\n'
got=$(canonicalize_dir "trees${nl}custom")
case "$got" in
  *"trees${nl}custom") ;;
  *) echo "newline truncated got=<$got>"; exit 1 ;;
esac
echo "OK"
`
	cmd := exec.Command(bashPath, "-c", helperTest, "_", scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("canonicalize_dir edge cases failed: %v\n%s", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "OK" {
		t.Fatalf("unexpected canonicalize_dir output: %q", string(out))
	}
}
