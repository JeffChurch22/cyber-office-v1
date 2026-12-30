package handoff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jbrinkman/kairon/internal/store"
)

func TestAbortInProgressMerge_RefusedMergePreservesStagedEdits(t *testing.T) {
	ctx := context.Background()
	f := newHandoffFixture(t)

	// Unit check: allowNoMergeHeadReset=false must preserve staged user edits when MERGE_HEAD is absent.
	preMergeOut, _, err := f.svc.runGit(ctx, f.local, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	preMergeHead := strings.TrimSpace(preMergeOut)

	stagedPath := filepath.Join(f.local, "user-staged.txt")
	if err := os.WriteFile(stagedPath, []byte("keep my staged edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := f.svc.runGit(ctx, f.local, nil, "add", "user-staged.txt"); err != nil {
		t.Fatalf("git add: %v (%s)", err, stderr)
	}

	if err := f.svc.abortInProgressMerge(ctx, preMergeHead, false); err == nil {
		t.Fatal("expected manual recovery error when tracked/staged changes exist without MERGE_HEAD")
	} else if !strings.Contains(err.Error(), "manual recovery") {
		t.Fatalf("expected manual recovery notice, got: %v", err)
	}

	got, err := os.ReadFile(stagedPath)
	if err != nil {
		t.Fatalf("staged user file disappeared: %v", err)
	}
	if string(got) != "keep my staged edit\n" {
		t.Fatalf("staged user file mutated: %q", string(got))
	}
	statusOut, _, err := f.svc.runGit(ctx, f.local, nil, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if !strings.Contains(statusOut, "A  user-staged.txt") {
		t.Fatalf("expected user-staged.txt to remain staged, got:\n%s", statusOut)
	}
}

func TestMergeIfApproved_RefusedMergePreservesStagedEdits(t *testing.T) {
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
		ID:             "v-pass-r11-refused",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        headSHA,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "ok",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Stub worktree-merge.sh simulates another actor staging an edit after
	// checkRepoRootClean, followed by Git refusing to start the merge (no MERGE_HEAD).
	scriptsDir := t.TempDir()
	rawCreate, err := os.ReadFile(filepath.Join(f.scriptsDir, "worktree-create.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "worktree-create.sh"), rawCreate, 0o755); err != nil {
		t.Fatal(err)
	}
	refusedMerge := "#!/bin/bash\nset -euo pipefail\nprintf 'user staged after clean check\\n' > shared.txt\ngit add shared.txt\ngit merge --no-ff \"$KAIRON_MERGE_SHA\"\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "worktree-merge.sh"), []byte(refusedMerge), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.MergeIfApproved(ctx, "CO-009"); err == nil {
		t.Fatal("expected MergeIfApproved to fail when Git refuses merge due to staged edit")
	}

	got, err := os.ReadFile(filepath.Join(f.local, "shared.txt"))
	if err != nil {
		t.Fatalf("expected staged shared.txt to survive refused merge: %v", err)
	}
	if string(got) != "user staged after clean check\n" {
		t.Fatalf("staged shared.txt was overwritten/wiped: %q", string(got))
	}
}

func TestAbortInProgressMerge_CleanTreeSkipsHeadAndLockChecks(t *testing.T) {
	ctx := context.Background()
	f := newHandoffFixture(t)

	// Clean tree with moved HEAD must return nil.
	movedHead := strings.Repeat("b", 40)
	if err := f.svc.abortInProgressMerge(ctx, movedHead, true); err != nil {
		t.Fatalf("expected clean tree with moved HEAD to return nil, got: %v", err)
	}

	// Clean tree with stale index.lock must return nil.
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

	if err := f.svc.abortInProgressMerge(ctx, preMergeHead, true); err != nil {
		t.Fatalf("expected clean tree with stale index.lock to return nil, got: %v", err)
	}
}

func TestAbortInProgressMerge_MergeHeadDirectoryReturnsError(t *testing.T) {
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
	if err := os.Mkdir(mergeHeadPath, 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(mergeHeadPath) }()

	if err := f.svc.abortInProgressMerge(ctx, preMergeHead, true); err == nil {
		t.Fatal("expected error when MERGE_HEAD is a directory left behind by git merge --abort")
	}
}

func TestWorktreeCreate_LeadingDashDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("leading-dash bash worktree test runs on Linux/macOS")
	}
	bashPath := resolveBashForTest(t)
	f := newHandoffFixture(t)
	scriptPath := filepath.Join(f.scriptsDir, "worktree-create.sh")

	for _, tc := range []struct {
		dir  string
		spec string
	}{
		{"-trees", "dash-spec"},
		{"-", "single-dash-spec"},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			cmd := exec.Command(bashPath, scriptPath, tc.spec)
			cmd.Dir = f.local
			cmd.Env = append(append([]string{}, f.env...), "KAIRON_WORKTREES_DIR="+tc.dir)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("worktree-create.sh with KAIRON_WORKTREES_DIR=%q failed: %v", tc.dir, err)
			}
			got := strings.TrimSuffix(string(out), "\n")
			resolvedRepo, err := filepath.EvalSymlinks(f.local)
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(resolvedRepo, tc.dir, tc.spec)
			if got != want {
				t.Fatalf("path mismatch for dir=%q: got=%q want=%q", tc.dir, got, want)
			}
		})
	}
}

func TestWorktreeCreate_MultilineNoFalseMatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("multiline bash worktree test runs on Linux/macOS")
	}
	bashPath := resolveBashForTest(t)
	f := newHandoffFixture(t)
	scriptPath := filepath.Join(f.scriptsDir, "worktree-create.sh")

	nlDir := filepath.Join(t.TempDir(), "dir\n")
	if err := os.MkdirAll(nlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-create directory for "WRONG" so [ -d "$WORKTREE_PATH" ] is true.
	// Before NUL-delimited matching, `grep -qxF` split the pattern on `\n` and
	// falsely matched the registered worktree `dir\n/t1`.
	if err := os.MkdirAll(filepath.Join(nlDir, "WRONG"), 0o755); err != nil {
		t.Fatal(err)
	}

	runWithDir := func(spec string) (string, error) {
		cmd := exec.Command(bashPath, scriptPath, spec)
		cmd.Dir = f.local
		cmd.Env = append(append([]string{}, f.env...), "KAIRON_WORKTREES_DIR="+nlDir)
		out, err := cmd.Output()
		return strings.TrimSuffix(string(out), "\n"), err
	}

	if _, err := runWithDir("t1"); err != nil {
		t.Fatalf("create t1 failed: %v", err)
	}

	// Running with spec "WRONG" must NOT falsely match t1 as existing; it should
	// attempt to create the worktree (and fail because the non-empty dir exists?
	// Actually an empty pre-created dir succeeds in git worktree add, so we put a
	// file in it so a false match exits 0 while a real attempt exits non-zero).
	if err := os.WriteFile(filepath.Join(nlDir, "WRONG", "blocker.txt"), []byte("block\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runWithDir("WRONG"); err == nil {
		t.Fatalf("expected WRONG not to falsely match registered multiline worktree t1, got exit 0 with out=%q", out)
	}
}
