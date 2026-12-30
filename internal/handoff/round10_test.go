package handoff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAbortInProgressMerge_NoMergeHeadResetsStagedAndKeepsUntracked(t *testing.T) {
	ctx := context.Background()
	f := newHandoffFixture(t)

	preMergeOut, _, err := f.svc.runGit(ctx, f.local, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	preMergeHead := strings.TrimSpace(preMergeOut)

	// Simulate a merge killed during a pre-merge-commit hook: staged file present,
	// MERGE_HEAD absent, HEAD unchanged, and an unrelated untracked file present.
	stagedFile := filepath.Join(f.local, "staged-from-merge.txt")
	if err := os.WriteFile(stagedFile, []byte("staged content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := f.svc.runGit(ctx, f.local, nil, "add", "staged-from-merge.txt"); err != nil {
		t.Fatalf("git add: %v (%s)", err, stderr)
	}
	untrackedFile := filepath.Join(f.local, "keep-untracked.txt")
	if err := os.WriteFile(untrackedFile, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := f.svc.abortInProgressMerge(ctx, preMergeHead, true); err != nil {
		t.Fatalf("abortInProgressMerge: %v", err)
	}

	statusOut, _, err := f.svc.runGit(ctx, f.local, nil, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if strings.TrimSpace(statusOut) != "" {
		t.Fatalf("expected clean tracked/staged state after abortInProgressMerge, got:\n%s", statusOut)
	}
	if _, err := os.Stat(stagedFile); !os.IsNotExist(err) {
		t.Fatalf("expected staged-from-merge.txt to be removed by reset --merge, stat err=%v", err)
	}
	gotUntracked, err := os.ReadFile(untrackedFile)
	if err != nil {
		t.Fatalf("expected untracked file to be preserved: %v", err)
	}
	if string(gotUntracked) != "keep me\n" {
		t.Fatalf("untracked file content mismatch: %q", string(gotUntracked))
	}
}

func TestAbortInProgressMerge_RefusesWhenHeadMovedOrIndexLocked(t *testing.T) {
	ctx := context.Background()
	f := newHandoffFixture(t)

	// Stage an edit so the dirty-tree guard actually executes.
	stagedFile := filepath.Join(f.local, "dirty-guard.txt")
	if err := os.WriteFile(stagedFile, []byte("staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := f.svc.runGit(ctx, f.local, nil, "add", "dirty-guard.txt"); err != nil {
		t.Fatalf("git add: %v (%s)", err, stderr)
	}

	// Case 1: HEAD moved past preMergeHead without MERGE_HEAD.
	movedHead := strings.Repeat("a", 40)
	if err := f.svc.abortInProgressMerge(ctx, movedHead, true); err == nil {
		t.Fatal("expected error when HEAD moved past preMergeHead")
	}

	// Case 2: index.lock exists while MERGE_HEAD is absent.
	preMergeOut, _, err := f.svc.runGit(ctx, f.local, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	preMergeHead := strings.TrimSpace(preMergeOut)
	indexLock, err := f.svc.repoGitPath(ctx, "index.lock")
	if err != nil {
		t.Fatalf("repoGitPath index.lock: %v", err)
	}
	if err := os.WriteFile(indexLock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(indexLock) }()

	if err := f.svc.abortInProgressMerge(ctx, preMergeHead, true); err == nil {
		t.Fatal("expected error when index.lock exists")
	}
	if _, err := os.Stat(indexLock); err != nil {
		t.Fatalf("expected abortInProgressMerge to leave unknown index.lock untouched: %v", err)
	}
}

func TestAbortInProgressMerge_CorruptMergeHeadIsCleared(t *testing.T) {
	ctx := context.Background()
	f := newHandoffFixture(t)

	preMergeOut, _, err := f.svc.runGit(ctx, f.local, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	preMergeHead := strings.TrimSpace(preMergeOut)
	mergeHeadPath, err := f.svc.repoGitPath(ctx, "MERGE_HEAD")
	if err != nil {
		t.Fatalf("repoGitPath MERGE_HEAD: %v", err)
	}
	for _, tc := range []struct {
		name    string
		content string
	}{
		{"empty", ""},
		{"corrupt", "not-a-valid-sha\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(mergeHeadPath, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Remove(mergeHeadPath) }()

			if err := f.svc.abortInProgressMerge(ctx, preMergeHead, true); err != nil {
				t.Fatalf("abortInProgressMerge(%s): %v", tc.name, err)
			}
			if _, statErr := os.Lstat(mergeHeadPath); !os.IsNotExist(statErr) {
				t.Fatalf("expected %s MERGE_HEAD to be removed, stat err=%v", tc.name, statErr)
			}
		})
	}
}

func TestWorktreeCreate_SymlinkDotDotMissingSubdirAndTrailingNewline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink + bash script edge-case test runs on Linux/macOS")
	}
	bashPath := resolveBashForTest(t)
	f := newHandoffFixture(t)
	scriptPath := filepath.Join(f.scriptsDir, "worktree-create.sh")

	runWithDir := func(dirEnv, spec string) (string, error) {
		cmd := exec.Command(bashPath, scriptPath, spec)
		cmd.Dir = f.local
		cmd.Env = append(append([]string{}, f.env...), "KAIRON_WORKTREES_DIR="+dirEnv)
		out, err := cmd.Output()
		return strings.TrimSuffix(string(out), "\n"), err
	}

	// Case 1: ./link/../trees where link -> realParent/child and ./trees also exists.
	// Physical resolution must yield realParent/trees/<spec> on both runs.
	realParent := filepath.Join(t.TempDir(), "real-parent")
	realChild := filepath.Join(realParent, "child")
	realSiblingTrees := filepath.Join(realParent, "trees")
	if err := os.MkdirAll(realChild, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realSiblingTrees, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.local, "trees"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realChild, filepath.Join(f.local, "link")); err != nil {
		t.Fatal(err)
	}
	resolvedSibling, err := filepath.EvalSymlinks(realSiblingTrees)
	if err != nil {
		t.Fatal(err)
	}
	wantDotDot := filepath.Join(resolvedSibling, "dotdot-spec")
	out1, err := runWithDir("./link/../trees", "dotdot-spec")
	if err != nil {
		t.Fatalf("dotdot run1 failed: %v", err)
	}
	out2, err := runWithDir("./link/../trees", "dotdot-spec")
	if err != nil {
		t.Fatalf("dotdot run2 failed: %v", err)
	}
	if out1 != wantDotDot || out2 != wantDotDot {
		t.Fatalf("dotdot mismatch: run1=%q run2=%q want=%q", out1, out2, wantDotDot)
	}

	// Case 2: Missing subfolder under a symlinked parent (./parent-link/newsub).
	// Run 1 must recompute physical path after mkdir + worktree add so both runs match.
	parentTarget := filepath.Join(t.TempDir(), "parent-target")
	if err := os.MkdirAll(parentTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(parentTarget, filepath.Join(f.local, "parent-link")); err != nil {
		t.Fatal(err)
	}
	resolvedParent, err := filepath.EvalSymlinks(parentTarget)
	if err != nil {
		t.Fatal(err)
	}
	wantSub := filepath.Join(resolvedParent, "newsub", "sub-spec")
	subOut1, err := runWithDir("./parent-link/newsub", "sub-spec")
	if err != nil {
		t.Fatalf("missing-sub run1 failed: %v", err)
	}
	subOut2, err := runWithDir("./parent-link/newsub", "sub-spec")
	if err != nil {
		t.Fatalf("missing-sub run2 failed: %v", err)
	}
	if subOut1 != wantSub || subOut2 != wantSub {
		t.Fatalf("missing-sub mismatch: run1=%q run2=%q want=%q", subOut1, subOut2, wantSub)
	}

	// Case 3: Trailing newline in KAIRON_WORKTREES_DIR is preserved.
	nlDir := filepath.Join(t.TempDir(), "trees-nl\n")
	if err := os.MkdirAll(nlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedNL, err := filepath.EvalSymlinks(nlDir)
	if err != nil {
		t.Fatal(err)
	}
	wantNL := resolvedNL + "/nl-spec"
	nlOut1, err := runWithDir(nlDir, "nl-spec")
	if err != nil {
		t.Fatalf("trailing-newline run1 failed: %v", err)
	}
	nlOut2, err := runWithDir(nlDir, "nl-spec")
	if err != nil {
		t.Fatalf("trailing-newline run2 failed: %v", err)
	}
	if nlOut1 != wantNL || nlOut2 != wantNL {
		t.Fatalf("trailing-newline mismatch: run1=%q run2=%q want=%q", nlOut1, nlOut2, wantNL)
	}
}

func TestRetireBranch_NoDerefPreservesSymrefTarget(t *testing.T) {
	ctx := context.Background()
	f := newHandoffFixture(t)

	headOut, _, err := f.svc.runGit(ctx, f.local, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(headOut)

	// 1. Go service retireMergedBranchAndWorktree must delete only the symref, not target.
	if _, stderr, err := f.svc.runGit(ctx, f.local, nil, "branch", "target-go", headSHA); err != nil {
		t.Fatalf("create target-go: %v (%s)", err, stderr)
	}
	if _, stderr, err := f.svc.runGit(ctx, f.local, nil, "symbolic-ref", "refs/heads/spec/sym-go", "refs/heads/target-go"); err != nil {
		t.Fatalf("create symref sym-go: %v (%s)", err, stderr)
	}
	if err := f.svc.retireMergedBranchAndWorktree(ctx, "sym-go", headSHA); err != nil {
		t.Fatalf("retireMergedBranchAndWorktree: %v", err)
	}
	if _, _, err := f.svc.runGit(ctx, f.local, nil, "show-ref", "--verify", "--quiet", "refs/heads/target-go"); err != nil {
		t.Fatalf("target-go branch was deleted by symref retirement!")
	}
	if _, _, err := f.svc.runGit(ctx, f.local, nil, "symbolic-ref", "--quiet", "refs/heads/spec/sym-go"); err == nil {
		t.Fatal("expected symref refs/heads/spec/sym-go to be deleted")
	}

	// 2. worktree-merge.sh must also pass --no-deref so target-sh is preserved.
	if _, stderr, err := f.svc.runGit(ctx, f.local, nil, "branch", "target-sh", headSHA); err != nil {
		t.Fatalf("create target-sh: %v (%s)", err, stderr)
	}
	if _, stderr, err := f.svc.runGit(ctx, f.local, nil, "symbolic-ref", "refs/heads/spec/sym-sh", "refs/heads/target-sh"); err != nil {
		t.Fatalf("create symref sym-sh: %v (%s)", err, stderr)
	}
	if _, stderr, err := f.svc.runScript(ctx, "worktree-merge.sh", []string{"KAIRON_MERGE_SHA=" + headSHA}, "sym-sh"); err != nil {
		t.Fatalf("worktree-merge.sh sym-sh failed: %v (%s)", err, stderr)
	}
	if _, _, err := f.svc.runGit(ctx, f.local, nil, "show-ref", "--verify", "--quiet", "refs/heads/target-sh"); err != nil {
		t.Fatalf("target-sh branch was deleted by worktree-merge.sh symref retirement!")
	}
	if _, _, err := f.svc.runGit(ctx, f.local, nil, "symbolic-ref", "--quiet", "refs/heads/spec/sym-sh"); err == nil {
		t.Fatal("expected symref refs/heads/spec/sym-sh to be deleted by worktree-merge.sh")
	}
}
