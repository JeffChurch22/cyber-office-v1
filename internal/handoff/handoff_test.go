package handoff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jbrinkman/kairon/internal/store"
	"github.com/jbrinkman/kairon/internal/territory"
)

type handoffFixture struct {
	t          *testing.T
	root       string
	origin     string
	local      string
	other      string
	scriptsDir string
	env        []string
	store      *store.Store
	svc        *Service
	baseSHA    string
}

func isolatedGitEnv(home string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "KAIRON_") ||
			strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=") ||
			strings.HasPrefix(kv, "LC_ALL=") || strings.HasPrefix(kv, "PWD=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Cyber Office Test",
		"GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Cyber Office Test",
		"GIT_COMMITTER_EMAIL=test@example.invalid",
		"LC_ALL=C",
	)
}

func newHandoffFixture(t *testing.T) *handoffFixture {
	t.Helper()
	for _, tool := range []string{"git", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found on PATH: %v", tool, err)
		}
	}

	scriptsDir, err := filepath.Abs(filepath.Join("..", "..", ".kairon", "scripts"))
	if err != nil {
		t.Fatalf("resolve scripts dir: %v", err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("create home dir: %v", err)
	}

	f := &handoffFixture{
		t:          t,
		root:       root,
		origin:     filepath.Join(root, "origin.git"),
		other:      filepath.Join(root, "other"),
		local:      filepath.Join(root, "local"),
		scriptsDir: scriptsDir,
		env:        isolatedGitEnv(home),
	}

	f.git(root, "init", "--quiet", "--bare", "--initial-branch=main", f.origin)
	f.git(root, "init", "--quiet", "--initial-branch=main", f.other)
	f.git(f.other, "remote", "add", "origin", f.origin)
	f.baseSHA = f.commitFile(f.other, "README.md", "initial repo\n", "initial commit")
	f.git(f.other, "push", "--quiet", "origin", "main")
	f.git(root, "clone", "--quiet", f.origin, f.local)

	dbPath := filepath.Join(f.local, ".office", "office.db")
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f.store = st

	// Seed default seat and ticket.
	ctx := context.Background()
	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID:         "backend-lead",
		Role:       "lead",
		Department: "Governance & State",
		Kind:       "permanent",
		Status:     "active",
	}, "system"); err != nil {
		t.Fatalf("seed seat: %v", err)
	}
	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID:         "qa-verifier",
		Role:       "qa_verifier",
		Department: "Quality",
		Kind:       "permanent",
		Status:     "active",
	}, "system"); err != nil {
		t.Fatalf("seed qa seat: %v", err)
	}
	f.seedTicket("CO-009", "main")

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	f.svc = svc
	return f
}

func (f *handoffFixture) seedTicket(ticketID, baseBranch string) {
	f.t.Helper()
	if _, err := f.store.CreateTicket(context.Background(), store.Ticket{
		ID:          ticketID,
		Title:       "Ticket " + ticketID,
		Department:  "Governance & State",
		Status:      "In Progress",
		OwnerSeatID: "backend-lead",
		BaseBranch:  baseBranch,
	}, "boss"); err != nil {
		f.t.Fatalf("seed ticket %s: %v", ticketID, err)
	}
}

func (f *handoffFixture) run(dir, name string, args ...string) (string, string, error) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = f.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (f *handoffFixture) git(dir string, args ...string) string {
	f.t.Helper()
	out, stderr, err := f.run(dir, "git", args...)
	if err != nil {
		f.t.Fatalf("git %s in %s: %v\nstderr: %s", strings.Join(args, " "), dir, err, stderr)
	}
	return strings.TrimSpace(out)
}

func (f *handoffFixture) commitFile(dir, relPath, content, msg string) string {
	f.t.Helper()
	full := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		f.t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		f.t.Fatalf("write %s: %v", full, err)
	}
	f.git(dir, "add", relPath)
	f.git(dir, "commit", "--quiet", "-m", msg)
	return f.git(dir, "rev-parse", "HEAD")
}

func (f *handoffFixture) createManualWorktree(ticketID string) string {
	f.t.Helper()
	wtPath := filepath.Join(f.local, ".worktrees", ticketID)
	f.git(f.local, "worktree", "add", "--no-track", wtPath, "-b", "spec/"+ticketID, "origin/main")
	return wtPath
}

func TestSubmit_RejectsMissingFieldsWithoutTouchingTray(t *testing.T) {
	f := newHandoffFixture(t)
	wt := f.createManualWorktree("CO-009")
	headSHA := f.commitFile(wt, "feature.txt", "hello\n", "add feature")

	validReq := SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		WorktreePath:        wt,
		BaseGitSHA:          f.baseSHA,
		HeadSHA:             headSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://github.com/JeffChurch22/cyber-office-v1/pull/99",
		DiffStat:            "feature.txt | 1 +\n1 file changed, 1 insertion(+)",
	}

	cases := []struct {
		name   string
		mutate func(*SubmitRequest)
	}{
		{"missing ticket_id", func(r *SubmitRequest) { r.TicketID = "" }},
		{"missing seat_id", func(r *SubmitRequest) { r.SeatID = "" }},
		{"missing base_git_sha", func(r *SubmitRequest) { r.BaseGitSHA = "" }},
		{"missing spec_version", func(r *SubmitRequest) { r.SpecVersion = "" }},
		{"missing qa_check_cmd", func(r *SubmitRequest) { r.QACheckCmd = "" }},
		{"missing staged_artifact_or_url", func(r *SubmitRequest) { r.StagedArtifactOrURL = "" }},
	}

	handoffRoot := filepath.Join(f.local, ".office", "handoff")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validReq
			tc.mutate(&req)
			_, err := f.svc.Submit(context.Background(), req)
			if !errors.Is(err, ErrMissingField) {
				t.Fatalf("Submit(%s) err = %v, want ErrMissingField", tc.name, err)
			}
			if _, statErr := os.Stat(handoffRoot); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("handoff tray directory %s was touched on invalid Submit (statErr=%v)", handoffRoot, statErr)
			}
		})
	}
}

func TestSubmit_RejectsDirtyWorktreeWithoutTouchingTray(t *testing.T) {
	f := newHandoffFixture(t)
	wt := f.createManualWorktree("CO-009")
	headSHA := f.commitFile(wt, "feature.txt", "hello\n", "add feature")

	// Leave an untracked file in the worktree.
	dirtyFile := filepath.Join(wt, "untracked.tmp")
	if err := os.WriteFile(dirtyFile, []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := f.svc.Submit(context.Background(), SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		WorktreePath:        wt,
		BaseGitSHA:          f.baseSHA,
		HeadSHA:             headSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("Submit(dirty untracked) err = %v, want ErrDirtyWorktree", err)
	}
	handoffRoot := filepath.Join(f.local, ".office", "handoff")
	if _, statErr := os.Stat(handoffRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("handoff tray directory %s was touched on dirty Submit (statErr=%v)", handoffRoot, statErr)
	}

	// Remove untracked file, modify tracked file (unstaged).
	if err := os.Remove(dirtyFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Submit(context.Background(), SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		WorktreePath:        wt,
		BaseGitSHA:          f.baseSHA,
		HeadSHA:             headSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("Submit(dirty modified) err = %v, want ErrDirtyWorktree", err)
	}
	if _, statErr := os.Stat(handoffRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("handoff tray directory %s was touched on modified Submit (statErr=%v)", handoffRoot, statErr)
	}
}

func TestSubmit_RejectsBranchNotBasedOnBaseSHA(t *testing.T) {
	f := newHandoffFixture(t)
	wt := f.createManualWorktree("CO-009")
	headSHA := f.commitFile(wt, "feature.txt", "hello\n", "add feature")

	// Advance origin/main with a newer commit that the worktree branch does NOT include.
	newerBaseSHA := f.commitFile(f.other, "upstream.txt", "upstream\n", "upstream commit")
	f.git(f.other, "push", "--quiet", "origin", "main")
	f.git(f.local, "fetch", "--quiet", "origin", "main")

	_, err := f.svc.Submit(context.Background(), SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		WorktreePath:        wt,
		BaseGitSHA:          newerBaseSHA,
		HeadSHA:             headSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if !errors.Is(err, ErrNotBasedOnBase) {
		t.Fatalf("Submit(stale base) err = %v, want ErrNotBasedOnBase", err)
	}
	handoffRoot := filepath.Join(f.local, ".office", "handoff")
	if _, statErr := os.Stat(handoffRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("handoff tray directory %s was touched on base mismatch (statErr=%v)", handoffRoot, statErr)
	}
}

func TestCreateWorktreeAndSubmit_WritesLockedManifestAndStoreRow(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if wtInfo.Branch != "spec/CO-009" {
		t.Fatalf("Branch = %q, want spec/CO-009", wtInfo.Branch)
	}
	if wtInfo.BaseGitSHA != f.baseSHA {
		t.Fatalf("BaseGitSHA = %q, want %q", wtInfo.BaseGitSHA, f.baseSHA)
	}
	if _, err := os.Stat(wtInfo.Path); err != nil {
		t.Fatalf("created worktree missing at %q: %v", wtInfo.Path, err)
	}

	// Submitting with no changes and no DiffStat fails before touching the tray.
	_, err = f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wtInfo.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://github.com/JeffChurch22/cyber-office-v1/pull/44",
	})
	if !errors.Is(err, ErrMissingField) {
		t.Fatalf("Submit(no diff) err = %v, want ErrMissingField", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.local, ".office", "handoff")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("handoff tray touched on empty diff submit: %v", statErr)
	}

	headSHA := f.commitFile(wtInfo.Path, "internal/handoff/feature.go", "package handoff\n", "implement feature")

	res, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wtInfo.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://github.com/JeffChurch22/cyber-office-v1/pull/44",
		PreReviewOK:         true,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if res.Handoff.HeadSHA != headSHA || res.Manifest.HeadSHA != headSHA {
		t.Fatalf("HeadSHA mismatch: store=%q manifest=%q want=%q", res.Handoff.HeadSHA, res.Manifest.HeadSHA, headSHA)
	}
	if res.Handoff.Status != "submitted" {
		t.Fatalf("Handoff.Status = %q, want submitted", res.Handoff.Status)
	}
	if !strings.Contains(res.Manifest.DiffStat, "feature.go") {
		t.Fatalf("DiffStat = %q, want mention of feature.go", res.Manifest.DiffStat)
	}

	// Read back from disk and SQLite.
	onDisk, err := ReadManifest(res.ManifestPath)
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if onDisk.TicketID != "CO-009" || onDisk.HeadSHA != headSHA || onDisk.BaseGitSHA != f.baseSHA || !onDisk.PreReviewOK {
		t.Fatalf("unexpected on-disk manifest: %+v", onDisk)
	}
	row, err := f.store.GetHandoff(ctx, res.Handoff.ID)
	if err != nil {
		t.Fatalf("GetHandoff: %v", err)
	}
	if row.HeadSHA != headSHA || row.BaseGitSHA != f.baseSHA {
		t.Fatalf("unexpected store row: %+v", row)
	}

	// Verify worktree.created and handoff.submitted events were logged.
	events, err := f.store.EventsSinceSeq(ctx, 0)
	if err != nil {
		t.Fatalf("EventsSinceSeq: %v", err)
	}
	var sawWT, sawSubmit bool
	for _, ev := range events {
		if ev.EventType == "worktree.created" && ev.EntityID == "CO-009" {
			sawWT = true
		}
		if ev.EventType == "handoff.submitted" && ev.EntityID == res.Handoff.ID {
			sawSubmit = true
		}
	}
	if !sawWT || !sawSubmit {
		t.Fatalf("expected worktree.created=%v and handoff.submitted=%v", sawWT, sawSubmit)
	}
}

func TestSubmit_RejectsResubmitWhenActiveHandoffLocked(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha1 := f.commitFile(wtInfo.Path, "a.txt", "v1\n", "v1")
	first, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("first Submit: %v", err)
	}

	// Second commit + resubmit while first handoff is still active must fail with ErrHandoffLocked.
	f.commitFile(wtInfo.Path, "a.txt", "v2\n", "v2")
	_, err = f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if !errors.Is(err, ErrHandoffLocked) {
		t.Fatalf("second Submit err = %v, want ErrHandoffLocked", err)
	}
	// Original manifest must remain untouched.
	onDisk, err := ReadManifest(first.ManifestPath)
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if onDisk.HeadSHA != sha1 {
		t.Fatalf("manifest HeadSHA = %q, want %q (untouched)", onDisk.HeadSHA, sha1)
	}
}

func TestSubmit_AllowsResubmitAfterQAFailedAndPreservesHistory(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha1 := f.commitFile(wtInfo.Path, "a.txt", "v1\n", "v1")
	first, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("first Submit: %v", err)
	}

	// Mark first handoff as qa_failed.
	if _, err := f.store.UpdateHandoffStatus(ctx, first.Handoff.ID, "qa_failed", "qa-verifier"); err != nil {
		t.Fatalf("UpdateHandoffStatus: %v", err)
	}

	sha2 := f.commitFile(wtInfo.Path, "a.txt", "v2\n", "fix bug")
	second, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("resubmit after qa_failed: %v", err)
	}
	if second.Manifest.HeadSHA != sha2 {
		t.Fatalf("second HeadSHA = %q, want %q", second.Manifest.HeadSHA, sha2)
	}

	// First handoff row must be superseded and its manifest archived in history.
	prevRow, err := f.store.GetHandoff(ctx, first.Handoff.ID)
	if err != nil {
		t.Fatalf("GetHandoff(first): %v", err)
	}
	if prevRow.Status != "superseded" {
		t.Fatalf("first handoff status = %q, want superseded", prevRow.Status)
	}
	archivePath := filepath.Join(filepath.Dir(first.ManifestPath), "handoff-"+first.Handoff.ID+".yaml")
	archived, err := ReadManifest(archivePath)
	if err != nil {
		t.Fatalf("ReadManifest(archive): %v", err)
	}
	if archived.HeadSHA != sha1 {
		t.Fatalf("archived HeadSHA = %q, want %q", archived.HeadSHA, sha1)
	}
}

func TestPrepareQAWorktree_ChecksOutExactDetachedHeadSHA(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	submittedSHA := f.commitFile(wtInfo.Path, "app.go", "package app // v1\n", "v1")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// Builder adds another commit after submitting — QA must still check out exact submittedSHA.
	f.commitFile(wtInfo.Path, "app.go", "package app // unsubmitted v2\n", "unsubmitted v2")

	qaWT, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
	if err != nil {
		t.Fatalf("PrepareQAWorktree: %v", err)
	}
	if qaWT.HeadSHA != submittedSHA {
		t.Fatalf("qaWT.HeadSHA = %q, want %q", qaWT.HeadSHA, submittedSHA)
	}
	if gotHead := f.git(qaWT.Path, "rev-parse", "HEAD"); gotHead != submittedSHA {
		t.Fatalf("QA worktree HEAD = %q, want %q", gotHead, submittedSHA)
	}
	// Confirm HEAD is detached (symbolic-ref HEAD fails).
	if _, _, symErr := f.run(qaWT.Path, "git", "symbolic-ref", "--quiet", "HEAD"); symErr == nil {
		t.Fatalf("QA worktree HEAD is attached to a branch; want detached HEAD")
	}
	raw, err := os.ReadFile(filepath.Join(qaWT.Path, "app.go"))
	if err != nil {
		t.Fatalf("read app.go in QA worktree: %v", err)
	}
	if string(raw) != "package app // v1\n" {
		t.Fatalf("QA worktree app.go = %q, want v1 content", string(raw))
	}

	// Second PrepareQAWorktree yields another fresh worktree without colliding.
	qaWT2, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
	if err != nil {
		t.Fatalf("second PrepareQAWorktree: %v", err)
	}
	if qaWT2.Path == qaWT.Path {
		t.Fatalf("second PrepareQAWorktree reused path %q; want a fresh worktree", qaWT2.Path)
	}

	// RemoveQAWorktree cleans up without touching handoff.yaml.
	if err := f.svc.RemoveQAWorktree(ctx, qaWT.Path); err != nil {
		t.Fatalf("RemoveQAWorktree: %v", err)
	}
	if _, err := os.Stat(qaWT.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("QA worktree still exists at %q: %v", qaWT.Path, err)
	}
	if _, err := ReadManifest(sub.ManifestPath); err != nil {
		t.Fatalf("handoff.yaml damaged after RemoveQAWorktree: %v", err)
	}
	if err := f.svc.RemoveQAWorktree(ctx, qaWT2.Path); err != nil {
		t.Fatalf("RemoveQAWorktree(2): %v", err)
	}
}

func TestMergeIfApproved_RejectsNoVerdict(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	f.commitFile(wtInfo.Path, "feature.go", "package feature\n", "add feature")
	if _, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	_, err = f.svc.MergeIfApproved(ctx, "CO-009")
	if !errors.Is(err, ErrMergeNotApproved) {
		t.Fatalf("MergeIfApproved(no verdict) err = %v, want ErrMergeNotApproved", err)
	}
	if mainHead := f.git(f.local, "rev-parse", "main"); mainHead != f.baseSHA {
		t.Fatalf("main moved to %s on rejected merge; want %s", mainHead, f.baseSHA)
	}
}

func TestMergeIfApproved_RejectsQAFail(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "feature.go", "package feature\n", "add feature")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-fail",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "FAIL",
		ReviewerSeatID: "qa-verifier",
		Summary:        "race test failed",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	_, err = f.svc.MergeIfApproved(ctx, "CO-009")
	if !errors.Is(err, ErrMergeNotApproved) || !errors.Is(err, ErrQAVetoed) {
		t.Fatalf("MergeIfApproved(FAIL) err = %v, want ErrMergeNotApproved & ErrQAVetoed", err)
	}
	if mainHead := f.git(f.local, "rev-parse", "main"); mainHead != f.baseSHA {
		t.Fatalf("main moved on FAIL verdict: %s", mainHead)
	}
}

func TestMergeIfApproved_RejectsStalePassFromOlderHeadSHA(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha1 := f.commitFile(wtInfo.Path, "feature.go", "package feature // v1\n", "v1")
	sub1, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("Submit v1: %v", err)
	}

	// QA passes sha1, then ticket gets failed/re-opened and builder submits sha2.
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-old",
		HandoffID:      sub1.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha1,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "v1 ok",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}
	if _, err := f.store.UpdateHandoffStatus(ctx, sub1.Handoff.ID, "qa_failed", "qa-verifier"); err != nil {
		t.Fatalf("UpdateHandoffStatus: %v", err)
	}

	f.commitFile(wtInfo.Path, "feature.go", "package feature // v2\n", "v2")
	if _, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	}); err != nil {
		t.Fatalf("Submit v2: %v", err)
	}

	_, err = f.svc.MergeIfApproved(ctx, "CO-009")
	if !errors.Is(err, ErrMergeNotApproved) || !errors.Is(err, ErrStaleApproval) {
		t.Fatalf("MergeIfApproved(stale PASS) err = %v, want ErrMergeNotApproved & ErrStaleApproval", err)
	}
	if mainHead := f.git(f.local, "rev-parse", "main"); mainHead != f.baseSHA {
		t.Fatalf("main moved on stale PASS: %s", mainHead)
	}
}

func TestMergeIfApproved_RejectsBranchTipMismatch(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha1 := f.commitFile(wtInfo.Path, "feature.go", "package feature // v1\n", "v1")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha1,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Sneak an unreviewed commit onto spec/CO-009 after QA PASS.
	f.commitFile(wtInfo.Path, "backdoor.go", "package feature\n", "sneaky commit")

	_, err = f.svc.MergeIfApproved(ctx, "CO-009")
	if !errors.Is(err, ErrMergeNotApproved) || !errors.Is(err, ErrHeadMismatch) {
		t.Fatalf("MergeIfApproved(branch tip moved) err = %v, want ErrMergeNotApproved & ErrHeadMismatch", err)
	}
	if mainHead := f.git(f.local, "rev-parse", "main"); mainHead != f.baseSHA {
		t.Fatalf("main moved when branch tip diverged from approved head_sha: %s", mainHead)
	}
}

func TestMergeIfApproved_MergesOnExactHeadSHAPass(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "merged_feature.txt", "ship it\n", "add merged feature")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://example.invalid/pr/44",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-exact",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "all tests green",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	res, err := f.svc.MergeIfApproved(ctx, "CO-009")
	if err != nil {
		t.Fatalf("MergeIfApproved(PASS): %v", err)
	}
	if res.ApprovalSource != "qa_pass" || res.VerdictID != "v-pass-exact" {
		t.Fatalf("unexpected approval result: %+v", res)
	}
	if res.HeadSHA != sha || res.MergeCommitSHA == "" || res.MergeCommitSHA == f.baseSHA {
		t.Fatalf("unexpected SHAs: %+v", res)
	}
	// Verify file landed on main, worktree removed, branch deleted, handoff.yaml preserved.
	content, err := os.ReadFile(filepath.Join(f.local, "merged_feature.txt"))
	if err != nil || string(content) != "ship it\n" {
		t.Fatalf("merged_feature.txt on main = %q, err = %v", string(content), err)
	}
	if _, err := os.Stat(wtInfo.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree %q still exists after merge", wtInfo.Path)
	}
	if _, err := ReadManifest(sub.ManifestPath); err != nil {
		t.Fatalf("handoff.yaml missing after merge: %v", err)
	}
	row, err := f.store.GetHandoff(ctx, sub.Handoff.ID)
	if err != nil || row.Status != "merged" {
		t.Fatalf("store handoff status = %q, err = %v, want merged", row.Status, err)
	}
}

func TestMergeIfApproved_CEOOverrideOnlyAllowsCEOAndLogsReasonAndSHA(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "hotfix.txt", "urgent fix\n", "urgent hotfix")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/45",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// QA vetoes first.
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-fail-hotfix",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "FAIL",
		ReviewerSeatID: "qa-verifier",
		Summary:        "flaky lint check",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Non-CEO override attempts must fail with ErrCEOOnly.
	for _, actor := range []string{"boss", "backend-lead", "qa-verifier", ""} {
		_, err := f.svc.RecordCEOOverride(ctx, CEOOverrideRequest{
			TicketID:  "CO-009",
			HandoffID: sub.Handoff.ID,
			HeadSHA:   sha,
			Actor:     actor,
			Reason:    "trying to bypass QA",
		})
		if !errors.Is(err, ErrCEOOnly) {
			t.Fatalf("RecordCEOOverride(actor=%q) err = %v, want ErrCEOOnly", actor, err)
		}
	}

	// CEO override with empty reason must fail.
	_, err = f.svc.RecordCEOOverride(ctx, CEOOverrideRequest{
		TicketID:  "CO-009",
		HandoffID: sub.Handoff.ID,
		HeadSHA:   sha,
		Actor:     "ceo",
		Reason:    "   ",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RecordCEOOverride(empty reason) err = %v, want ErrInvalidInput", err)
	}

	// Real CEO override succeeds and logs both reason and head_sha.
	const reason = "Emergency production hotfix approved by Jeff"
	ev, err := f.svc.RecordCEOOverride(ctx, CEOOverrideRequest{
		TicketID:  "CO-009",
		HandoffID: sub.Handoff.ID,
		HeadSHA:   sha,
		Actor:     "ceo",
		Reason:    reason,
	})
	if err != nil {
		t.Fatalf("RecordCEOOverride(ceo): %v", err)
	}
	if ev.EventType != "ceo.override_recorded" || !strings.Contains(string(ev.Payload), reason) || !strings.Contains(string(ev.Payload), sha) {
		t.Fatalf("override event missing reason/head_sha: type=%q payload=%s", ev.EventType, string(ev.Payload))
	}

	res, err := f.svc.MergeIfApproved(ctx, "CO-009")
	if err != nil {
		t.Fatalf("MergeIfApproved(ceo override): %v", err)
	}
	if res.ApprovalSource != "ceo_override" || res.OverrideReason != reason || res.HeadSHA != sha {
		t.Fatalf("unexpected CEO override merge result: %+v", res)
	}
	if !strings.Contains(string(res.Event.Payload), reason) || !strings.Contains(string(res.Event.Payload), sha) {
		t.Fatalf("merge.completed event missing override reason or head_sha: %s", string(res.Event.Payload))
	}
}

func TestMergeIfApproved_RejectsStaleCEOOverrideFromOlderHeadSHA(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha1 := f.commitFile(wtInfo.Path, "hotfix.txt", "v1\n", "v1")
	sub1, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/46",
	})
	if err != nil {
		t.Fatalf("Submit v1: %v", err)
	}
	if _, err := f.svc.RecordCEOOverride(ctx, CEOOverrideRequest{
		TicketID:  "CO-009",
		HandoffID: sub1.Handoff.ID,
		HeadSHA:   sha1,
		Actor:     "ceo",
		Reason:    "Approved only v1",
	}); err != nil {
		t.Fatalf("RecordCEOOverride: %v", err)
	}
	if _, err := f.store.UpdateHandoffStatus(ctx, sub1.Handoff.ID, "qa_failed", "qa-verifier"); err != nil {
		t.Fatalf("UpdateHandoffStatus: %v", err)
	}
	f.commitFile(wtInfo.Path, "hotfix.txt", "v2\n", "v2")
	if _, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/46",
	}); err != nil {
		t.Fatalf("Submit v2: %v", err)
	}

	_, err = f.svc.MergeIfApproved(ctx, "CO-009")
	if !errors.Is(err, ErrMergeNotApproved) || !errors.Is(err, ErrStaleApproval) {
		t.Fatalf("MergeIfApproved(stale CEO override) err = %v, want ErrMergeNotApproved & ErrStaleApproval", err)
	}
}

func TestMergeIfApproved_HandlesMergeConflictCleanly(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "README.md", "branch version\n", "branch change")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/47",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-conflict",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "passed before main diverged",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Create a conflicting commit directly on main.
	f.commitFile(f.local, "README.md", "main conflicting version\n", "main conflict")

	_, err = f.svc.MergeIfApproved(ctx, "CO-009")
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("MergeIfApproved(conflict) err = %v, want ErrMergeConflict", err)
	}
	// Main repo must be clean (merge aborted) and handoff must NOT be marked merged.
	if err := f.svc.checkRepoRootClean(ctx); err != nil {
		t.Fatalf("repo root dirty after aborted merge: %v", err)
	}
	row, err := f.store.GetHandoff(ctx, sub.Handoff.ID)
	if err != nil || row.Status != "submitted" {
		t.Fatalf("handoff status after conflict = %q (err=%v), want submitted", row.Status, err)
	}
	if _, err := ReadManifest(sub.ManifestPath); err != nil {
		t.Fatalf("handoff.yaml damaged after conflict: %v", err)
	}
}

func TestCleanupWorktrees_CleansCrashedAndOrphanWorktreesPreservingHandoffHistory(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// 1. Submit CO-009 (with a failed attempt archived in history) and leave a locked QA worktree behind.
	wt009, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree CO-009: %v", err)
	}
	f.commitFile(wt009.Path, "v1.txt", "v1\n", "v1")
	sub1, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("Submit v1: %v", err)
	}
	if _, err := f.store.UpdateHandoffStatus(ctx, sub1.Handoff.ID, "qa_failed", "qa-verifier"); err != nil {
		t.Fatalf("mark qa_failed: %v", err)
	}
	f.commitFile(wt009.Path, "v2.txt", "v2\n", "v2")
	sub2, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("Submit v2: %v", err)
	}

	qaWT, err := f.svc.PrepareQAWorktree(ctx, sub2.Handoff.ID)
	if err != nil {
		t.Fatalf("PrepareQAWorktree: %v", err)
	}
	// Lock the QA worktree and simulate a crashed owner process (dead PID + expired lease).
	f.git(f.local, "worktree", "lock", qaWT.Path)
	crashedNow := time.Now().UTC().Add(2 * time.Hour)
	f.svc.now = func() time.Time { return crashedNow }
	f.svc.isProcessAlive = func(int) bool { return false }

	// 2. Create a second ticket CO-010 that stays actively in progress (must NOT be deleted).
	f.seedTicket("CO-010", "main")
	wt010, err := f.svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree CO-010: %v", err)
	}
	f.commitFile(wt010.Path, "active.txt", "still working\n", "active work")

	// 3. Create a third ticket CO-011 whose handoff is already marked merged, simulating a crash before worktree removal.
	f.seedTicket("CO-011", "main")
	wt011, err := f.svc.CreateWorktree(ctx, "CO-011", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree CO-011: %v", err)
	}
	f.commitFile(wt011.Path, "done.txt", "done\n", "done work")
	sub011, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-011",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/11",
	})
	if err != nil {
		t.Fatalf("Submit CO-011: %v", err)
	}
	if _, err := f.store.UpdateHandoffStatus(ctx, sub011.Handoff.ID, "merged", "merge-service"); err != nil {
		t.Fatalf("mark CO-011 merged: %v", err)
	}

	// 4. Create a prunable crashed worktree (registered then directory deleted externally).
	f.seedTicket("CO-012", "main")
	wt012, err := f.svc.CreateWorktree(ctx, "CO-012", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree CO-012: %v", err)
	}
	if err := os.RemoveAll(wt012.Path); err != nil {
		t.Fatalf("simulate vanished worktree dir: %v", err)
	}

	// 5. Create an orphan unregistered directory inside .worktrees/ from a mid-create crash.
	orphanDir := filepath.Join(f.local, ".worktrees", "crashed-orphan")
	if err := os.MkdirAll(orphanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "partial.tmp"), []byte("crash"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 6. Verify territory StoreHandoffLockChecker sees CO-009 locked before cleanup.
	lockChecker := territory.NewStoreHandoffLockChecker(f.store)
	locked, err := lockChecker.IsHandoffLocked(ctx, "CO-009")
	if err != nil || !locked {
		t.Fatalf("IsHandoffLocked(CO-009) = (%v, %v), want (true, nil)", locked, err)
	}

	// Run CleanupWorktrees.
	report, err := f.svc.CleanupWorktrees(ctx)
	if err != nil {
		t.Fatalf("CleanupWorktrees: %v", err)
	}
	if !report.Pruned {
		t.Fatalf("expected report.Pruned = true")
	}

	// Locked QA worktree, merged CO-011 worktree, and orphan dir must be gone.
	for _, removed := range []string{qaWT.Path, wt011.Path, orphanDir} {
		if _, statErr := os.Stat(removed); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected %q to be cleaned up, statErr = %v", removed, statErr)
		}
	}
	// Active CO-010 and submitted CO-009 worktrees must stay intact.
	for _, kept := range []string{wt010.Path, wt009.Path} {
		if _, statErr := os.Stat(kept); statErr != nil {
			t.Fatalf("expected active worktree %q to be preserved: %v", kept, statErr)
		}
	}

	// All handoff.yaml history (current + archived + merged) must be 100% preserved.
	archivePath := filepath.Join(filepath.Dir(sub1.ManifestPath), "handoff-"+sub1.Handoff.ID+".yaml")
	for _, manifestPath := range []string{sub2.ManifestPath, archivePath, sub011.ManifestPath} {
		if _, err := ReadManifest(manifestPath); err != nil {
			t.Fatalf("handoff manifest %q lost or corrupted during cleanup: %v", manifestPath, err)
		}
	}

	// Prunable CO-012 metadata must be gone from `git worktree list --porcelain`.
	wtList := f.git(f.local, "worktree", "list", "--porcelain")
	if strings.Contains(wtList, "CO-012") || strings.Contains(wtList, qaWT.Name) {
		t.Fatalf("stale worktree still registered in git worktree list:\n%s", wtList)
	}
}

func TestService_ConcurrentOperationsRaceFree(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	tickets := []string{"CO-101", "CO-102", "CO-103"}
	for _, id := range tickets {
		f.seedTicket(id, "main")
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(tickets))

	for _, id := range tickets {
		wg.Add(1)
		go func(ticketID string) {
			defer wg.Done()
			wt, err := f.svc.CreateWorktree(ctx, ticketID, "main", "backend-lead")
			if err != nil {
				errs <- err
				return
			}
			// Commit a unique file in this ticket's isolated worktree.
			full := filepath.Join(wt.Path, ticketID+".txt")
			if err := os.WriteFile(full, []byte(ticketID+"\n"), 0o644); err != nil {
				errs <- err
				return
			}
			if _, _, err := f.run(wt.Path, "git", "add", ticketID+".txt"); err != nil {
				errs <- err
				return
			}
			if _, _, err := f.run(wt.Path, "git", "commit", "--quiet", "-m", "commit "+ticketID); err != nil {
				errs <- err
				return
			}
			sub, err := f.svc.Submit(ctx, SubmitRequest{
				TicketID:            ticketID,
				SeatID:              "backend-lead",
				BaseGitSHA:          wt.BaseGitSHA,
				SpecVersion:         "v1",
				QACheckCmd:          "go test ./...",
				StagedArtifactOrURL: "https://example.invalid/pr/" + ticketID,
			})
			if err != nil {
				errs <- err
				return
			}
			qaWT, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
			if err != nil {
				errs <- err
				return
			}
			if err := f.svc.RemoveQAWorktree(ctx, qaWT.Path); err != nil {
				errs <- err
				return
			}
			if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
				ID:             "v-" + ticketID,
				HandoffID:      sub.Handoff.ID,
				TicketID:       ticketID,
				HeadSHA:        sub.Handoff.HeadSHA,
				Verdict:        "PASS",
				ReviewerSeatID: "qa-verifier",
				Summary:        "ok",
			}, "qa-verifier"); err != nil {
				errs <- err
				return
			}
			if _, err := f.svc.MergeIfApproved(ctx, ticketID); err != nil {
				errs <- err
				return
			}
		}(id)
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent workflow failed: %v", err)
	}
	for _, id := range tickets {
		if _, err := os.Stat(filepath.Join(f.local, id+".txt")); err != nil {
			t.Fatalf("expected merged file %s.txt on main: %v", id, err)
		}
	}
}

func TestHardening_ConfigTraversalSymlinksAndRollback(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// 1. NewService rejects invalid configurations.
	if _, err := NewService(Config{RepoRoot: "", Store: f.store}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewService(empty repo) err = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewService(Config{RepoRoot: f.local, Store: nil}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewService(nil store) err = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewService(Config{RepoRoot: f.local, Store: f.store, ScriptsDir: t.TempDir()}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewService(missing scripts) err = %v, want ErrInvalidConfig", err)
	}

	// 2. Path traversal and git-flag ticket IDs are rejected before touching git or disk.
	for _, badID := range []string{"../evil", "CO/009", "-flag", "CO..009", ".hidden", "CO-009.lock"} {
		if _, err := f.svc.CreateWorktree(ctx, badID, "main", "backend-lead"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("CreateWorktree(%q) err = %v, want ErrInvalidInput", badID, err)
		}
		if _, err := f.svc.MergeIfApproved(ctx, badID); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("MergeIfApproved(%q) err = %v, want ErrInvalidInput", badID, err)
		}
	}

	// 3. RemoveQAWorktree refuses non-QA worktrees and handoff paths.
	if err := f.svc.RemoveQAWorktree(ctx, filepath.Join(f.local, ".office", "handoff", "CO-009")); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RemoveQAWorktree(handoff dir) err = %v, want ErrInvalidInput", err)
	}
	if err := f.svc.RemoveQAWorktree(ctx, filepath.Join(f.local, ".worktrees", "CO-009")); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RemoveQAWorktree(dev worktree) err = %v, want ErrInvalidInput", err)
	}

	// 4. Duplicate HandoffID on resubmission after qa_failed must fail without superseding prior row.
	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	f.commitFile(wt.Path, "dup.txt", "v1\n", "v1")
	first, err := f.svc.Submit(ctx, SubmitRequest{
		HandoffID:           "hoff-dup-1",
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err != nil {
		t.Fatalf("first Submit: %v", err)
	}
	if _, err := f.store.UpdateHandoffStatus(ctx, first.Handoff.ID, "qa_failed", "qa-verifier"); err != nil {
		t.Fatalf("UpdateHandoffStatus: %v", err)
	}
	f.commitFile(wt.Path, "dup.txt", "v2\n", "v2")
	_, err = f.svc.Submit(ctx, SubmitRequest{
		HandoffID:           "hoff-dup-1",
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/1",
	})
	if err == nil {
		t.Fatalf("expected error on duplicate HandoffID resubmit")
	}
	prevRow, err := f.store.GetHandoff(ctx, first.Handoff.ID)
	if err != nil {
		t.Fatalf("GetHandoff(first): %v", err)
	}
	if prevRow.Status != "qa_failed" {
		t.Fatalf("prior handoff status = %q after failed duplicate submit, want qa_failed", prevRow.Status)
	}

	// 5. CleanupWorktrees removes a symlink inside .worktrees/ without deleting its outside target.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "precious.txt")
	if err := os.WriteFile(outsideFile, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(f.local, ".worktrees", "evil-link")
	if err := os.Symlink(outsideDir, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
		t.Fatalf("CleanupWorktrees: %v", err)
	}
	if _, err := os.Lstat(linkPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink %q still exists after cleanup: %v", linkPath, err)
	}
	if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "keep me" {
		t.Fatalf("outside target damaged by symlink cleanup: data=%q err=%v", string(data), err)
	}
}

func TestEnv_DefaultNilEnvPreservesProcessEnvAndStripsGitOverrides(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// Create a decoy repo to poison GIT_DIR.
	decoy := filepath.Join(f.root, "decoy")
	f.git(f.root, "init", "--quiet", "--initial-branch=main", decoy)
	f.commitFile(decoy, "decoy.txt", "decoy\n", "decoy commit")

	t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
	t.Setenv("GIT_WORK_TREE", decoy)
	t.Setenv("GIT_AUTHOR_NAME", "Cyber Office Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Cyber Office Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")

	// Config.Env == nil must preserve PATH/HOME while stripping GIT_DIR/GIT_WORK_TREE.
	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
	})
	if err != nil {
		t.Fatalf("NewService(nil env): %v", err)
	}

	wtInfo, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree with nil Config.Env failed: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "env_ok.txt", "ok\n", "env ok")
	sub, err := svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wtInfo.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/101",
	})
	if err != nil {
		t.Fatalf("Submit with nil Config.Env + poisoned GIT_DIR failed: %v", err)
	}
	qaWT, err := svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
	if err != nil {
		t.Fatalf("PrepareQAWorktree with poisoned GIT_DIR failed: %v", err)
	}
	if qaWT.HeadSHA != sha {
		t.Fatalf("qaWT.HeadSHA = %q, want %q", qaWT.HeadSHA, sha)
	}
	if err := svc.RemoveQAWorktree(ctx, qaWT.Path); err != nil {
		t.Fatalf("RemoveQAWorktree failed: %v", err)
	}
}

func TestManifestIntegrity_FailClosedOnCorruptMissingSymlinkAndTamperedFields(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "integrity.txt", "v1\n", "v1")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/102",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-int",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	origBytes, err := os.ReadFile(sub.ManifestPath)
	if err != nil {
		t.Fatalf("read original manifest: %v", err)
	}

	// 1. Corrupt YAML must fail closed in PrepareQAWorktree and MergeIfApproved.
	if err := os.WriteFile(sub.ManifestPath, []byte(":::not valid yaml:::"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID); err == nil {
		t.Fatalf("PrepareQAWorktree succeeded with corrupt handoff.yaml; want fail-closed error")
	}
	if _, err := f.svc.MergeIfApproved(ctx, "CO-009"); err == nil {
		t.Fatalf("MergeIfApproved succeeded with corrupt handoff.yaml; want fail-closed error")
	}

	// 2. Deleted handoff.yaml must fail closed in PrepareQAWorktree.
	if err := os.Remove(sub.ManifestPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID); err == nil {
		t.Fatalf("PrepareQAWorktree succeeded with missing handoff.yaml; want fail-closed error")
	}

	// 3. Forged handoff_id and tampered base_git_sha must fail closed in both methods.
	forged := sub.Manifest
	forged.HandoffID = "forged-id"
	forged.BaseGitSHA = "deadbeef"
	forgedBytes, err := forged.MarshalYAML()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sub.ManifestPath, forgedBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID); err == nil {
		t.Fatalf("PrepareQAWorktree succeeded with tampered handoff_id/base_git_sha; want fail-closed error")
	}
	if _, err := f.svc.MergeIfApproved(ctx, "CO-009"); err == nil {
		t.Fatalf("MergeIfApproved succeeded with tampered handoff_id/base_git_sha; want fail-closed error")
	}

	// 4. External symlink at handoff.yaml must be rejected even with matching content.
	outsideFile := filepath.Join(t.TempDir(), "external-handoff.yaml")
	if err := os.WriteFile(outsideFile, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sub.ManifestPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, sub.ManifestPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID); err == nil {
		t.Fatalf("PrepareQAWorktree followed symlink handoff.yaml; want fail-closed error")
	}
	if _, err := f.svc.MergeIfApproved(ctx, "CO-009"); err == nil {
		t.Fatalf("MergeIfApproved followed symlink handoff.yaml; want fail-closed error")
	}
}

func TestMergeIfApproved_QAFailVetoWinsOnTimestampTie(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "veto.txt", "bad\n", "bad change")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/103",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// Record FAIL with lexicographically smaller ID and PASS with larger ID.
	// Even if PASS were recorded after or at the exact same timestamp, FAIL must veto qa_pass.
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-a-fail",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "FAIL",
		ReviewerSeatID: "qa-verifier",
		Summary:        "critical defect",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict FAIL: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-z-pass",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "conflicting pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict PASS: %v", err)
	}

	_, err = f.svc.MergeIfApproved(ctx, "CO-009")
	if !errors.Is(err, ErrMergeNotApproved) || !errors.Is(err, ErrQAVetoed) {
		t.Fatalf("MergeIfApproved(FAIL+PASS conflict) err = %v, want ErrMergeNotApproved & ErrQAVetoed", err)
	}
	if mainHead := f.git(f.local, "rev-parse", "main"); mainHead != f.baseSHA {
		t.Fatalf("main moved to %s despite FAIL veto", mainHead)
	}
}

func TestCleanupAndRemoveQAWorktree_ProtectsQAPrefixedBuilderAndActiveQA(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// 1. Builder ticket whose ID begins with "qa-".
	f.seedTicket("qa-101", "main")
	wtQA101, err := f.svc.CreateWorktree(ctx, "qa-101", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(qa-101): %v", err)
	}
	wipFile := filepath.Join(wtQA101.Path, "wip.go")
	if err := os.WriteFile(wipFile, []byte("package wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// RemoveQAWorktree must refuse an attached builder worktree even with "qa-" prefix.
	if err := f.svc.RemoveQAWorktree(ctx, wtQA101.Path); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RemoveQAWorktree(qa-101 builder) err = %v, want ErrInvalidInput", err)
	}

	// 2. Active QA worktree owned by live process with unexpired lease.
	wt009, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-009): %v", err)
	}
	f.commitFile(wt009.Path, "feature.txt", "v1\n", "v1")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/104",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	activeQA, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
	if err != nil {
		t.Fatalf("PrepareQAWorktree: %v", err)
	}

	// CleanupWorktrees must preserve both qa-101 builder worktree AND active QA worktree.
	if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
		t.Fatalf("CleanupWorktrees: %v", err)
	}
	if data, err := os.ReadFile(wipFile); err != nil || string(data) != "package wip\n" {
		t.Fatalf("qa-101 builder wip.go lost or altered: data=%q err=%v", string(data), err)
	}
	if _, err := os.Stat(activeQA.Path); err != nil {
		t.Fatalf("active QA worktree %q was deleted during live run: %v", activeQA.Path, err)
	}
}

func TestSubmit_RejectsDetachedHeadWrongBranchAndForeignRepo(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// 1. Detached HEAD inside .worktrees/CO-009.
	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "detached.txt", "v1\n", "v1")
	f.git(wtInfo.Path, "checkout", "--quiet", "--detach", sha)

	_, err = f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/105",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Submit(detached HEAD) err = %v, want ErrInvalidInput", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.local, ".office", "handoff")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("handoff tray touched on detached HEAD submit: %v", statErr)
	}

	// 2. Worktree checked out on a different ticket's branch.
	f.seedTicket("CO-999", "main")
	otherWT, err := f.svc.CreateWorktree(ctx, "CO-999", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-999): %v", err)
	}
	f.commitFile(otherWT.Path, "other.txt", "other\n", "other")
	_, err = f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		WorktreePath:        otherWT.Path,
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/105",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Submit(wrong branch) err = %v, want ErrInvalidInput", err)
	}

	// 3. Foreign Git repo whose commits do not belong to RepoRoot.
	foreign := filepath.Join(f.root, "foreign-repo")
	f.git(f.root, "init", "--quiet", "--initial-branch=main", foreign)
	foreignBase := f.commitFile(foreign, "f.txt", "base\n", "foreign base")
	f.git(foreign, "checkout", "--quiet", "-b", "spec/CO-009")
	f.commitFile(foreign, "f.txt", "head\n", "foreign head")
	_, err = f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		WorktreePath:        foreign,
		BaseGitSHA:          foreignBase,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/105",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Submit(foreign repo) err = %v, want ErrInvalidInput", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.local, ".office", "handoff")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("handoff tray touched on foreign repo submit: %v", statErr)
	}
}

func TestCustomWorktreesDir_EndToEnd(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	customWTDir := filepath.Join(f.local, "custom-worktrees")
	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		WorktreesDir:      customWTDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService(custom worktrees dir): %v", err)
	}

	wtInfo, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	wantWT := filepath.Join(customWTDir, "CO-009")
	if filepath.Clean(wtInfo.Path) != filepath.Clean(wantWT) {
		t.Fatalf("wtInfo.Path = %q, want %q", wtInfo.Path, wantWT)
	}
	sha := f.commitFile(wtInfo.Path, "custom_wt.txt", "works\n", "custom worktrees dir")

	// Submit without WorktreePath must find the worktree inside customWTDir.
	sub, err := svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wtInfo.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/106",
	})
	if err != nil {
		t.Fatalf("Submit(custom worktrees dir): %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-custom",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "ok",
	}, "qa-verifier"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MergeIfApproved(ctx, "CO-009"); err != nil {
		t.Fatalf("MergeIfApproved(custom worktrees dir): %v", err)
	}
	if _, err := os.Stat(wantWT); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("custom worktree %q still exists after clean merge", wantWT)
	}
}

func TestMergeIfApproved_PreservesDirtyBuilderWorktreeAndRecoversPostMergeCrash(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// Part 1: Dirty builder worktree must not be force-deleted during merge.
	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wtInfo.Path, "clean_merge.txt", "ship\n", "ship feature")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          f.baseSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/107",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-dirty-preserve",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatal(err)
	}

	// Builder creates an untracked notes file AFTER submit and QA pass.
	notesPath := filepath.Join(wtInfo.Path, "uncommitted_notes.txt")
	if err := os.WriteFile(notesPath, []byte("keep my notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.MergeIfApproved(ctx, "CO-009")
	if err != nil {
		t.Fatalf("MergeIfApproved(dirty builder wt): %v", err)
	}
	if res.HeadSHA != sha {
		t.Fatalf("HeadSHA = %q, want %q", res.HeadSHA, sha)
	}
	if data, err := os.ReadFile(notesPath); err != nil || string(data) != "keep my notes\n" {
		t.Fatalf("uncommitted builder file deleted during merge: data=%q err=%v", string(data), err)
	}

	// Part 2: Post-merge crash recovery (Git merged and retired spec/CO-010 before SQLite updated).
	f.seedTicket("CO-010", "main")
	wt010, err := f.svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree CO-010: %v", err)
	}
	sha010 := f.commitFile(wt010.Path, "recover.txt", "recover\n", "recover feature")
	sub010, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-010",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt010.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/108",
	})
	if err != nil {
		t.Fatalf("Submit CO-010: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-recover",
		HandoffID:      sub010.Handoff.ID,
		TicketID:       "CO-010",
		HeadSHA:        sha010,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatal(err)
	}
	// Simulate crash right after worktree-merge.sh finished Git merge + removed worktree + deleted branch,
	// before SQLite handoff status was updated to "merged".
	f.git(f.local, "merge", "--no-ff", sha010, "-m", "Merge spec/CO-010 ("+sha010+")")
	expectedMergeSHA := f.git(f.local, "rev-parse", "HEAD")
	f.git(f.local, "worktree", "remove", wt010.Path)
	f.git(f.local, "branch", "-d", "spec/CO-010")

	recovered, err := f.svc.MergeIfApproved(ctx, "CO-010")
	if err != nil {
		t.Fatalf("MergeIfApproved recovery failed: %v", err)
	}
	if recovered.MergeCommitSHA != expectedMergeSHA {
		t.Fatalf("recovered MergeCommitSHA = %q, want %q", recovered.MergeCommitSHA, expectedMergeSHA)
	}
	row010, err := f.store.GetHandoff(ctx, sub010.Handoff.ID)
	if err != nil || row010.Status != "merged" {
		t.Fatalf("recovered handoff status = %q (err=%v), want merged", row010.Status, err)
	}
}

func TestWorktreeMergeScript_PinsExactMergeSHAWhenBranchAdvances(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	approvedSHA := f.commitFile(wtInfo.Path, "approved.txt", "approved\n", "approved commit")
	// Simulate concurrent builder commit advancing spec/CO-009 AFTER approval check.
	unapprovedSHA := f.commitFile(wtInfo.Path, "unapproved.txt", "sneaky\n", "unapproved commit")
	if approvedSHA == unapprovedSHA {
		t.Fatalf("expected distinct SHAs")
	}

	// Run worktree-merge.sh pinned to approvedSHA via KAIRON_MERGE_SHA.
	_, stderr, err := f.svc.runScript(ctx, "worktree-merge.sh", []string{
		"KAIRON_WORKTREES_DIR=" + f.svc.worktreesDirForScript(),
		"KAIRON_MERGE_SHA=" + approvedSHA,
	}, "CO-009")
	if err != nil {
		t.Fatalf("worktree-merge.sh pinned to %s failed: %v (%s)", approvedSHA, err, stderr)
	}

	// Verify HEAD^2 is EXACTLY approvedSHA and unapproved.txt is NOT on main.
	if p2 := f.git(f.local, "rev-parse", "HEAD^2"); p2 != approvedSHA {
		t.Fatalf("merge commit HEAD^2 = %q, want exact approvedSHA %q", p2, approvedSHA)
	}
	if _, err := os.Stat(filepath.Join(f.local, "approved.txt")); err != nil {
		t.Fatalf("expected approved.txt on main: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.local, "unapproved.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unapproved.txt leaked onto main (statErr=%v)", err)
	}
	// Advanced builder worktree and spec/CO-009 branch must be preserved!
	if _, err := os.Stat(wtInfo.Path); err != nil {
		t.Fatalf("advanced builder worktree was removed: %v", err)
	}
	if branchHead := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009"); branchHead != unapprovedSHA {
		t.Fatalf("spec/CO-009 = %q, want preserved %q", branchHead, unapprovedSHA)
	}
}

func TestCleanupWorktrees_HandlesNewlineInRepoPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("newline in directory names is not permitted on Windows")
	}
	f := newHandoffFixture(t)
	ctx := context.Background()

	nlRepo := filepath.Join(f.root, "repo\nwith-newline")
	f.git(f.root, "clone", "--quiet", f.origin, nlRepo)
	dbPath := filepath.Join(nlRepo, ".office", "office.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active",
	}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, store.Ticket{
		ID: "CO-009", Title: "NL Repo", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main",
	}, "boss"); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		RepoRoot:          nlRepo,
		Store:             st,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService(newline repo): %v", err)
	}
	wtInfo, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	wipFile := filepath.Join(wtInfo.Path, "keep.txt")
	if err := os.WriteFile(wipFile, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.CleanupWorktrees(ctx); err != nil {
		t.Fatalf("CleanupWorktrees: %v", err)
	}
	if data, err := os.ReadFile(wipFile); err != nil || string(data) != "keep\n" {
		t.Fatalf("active worktree in newline-named repo was deleted by orphan sweep: data=%q err=%v", string(data), err)
	}
}

func TestSubmit_CrossInstanceAtomicLock(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	f.commitFile(wtInfo.Path, "race.txt", "content\n", "race commit")

	svc2, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService(2): %v", err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, s := range []*Service{f.svc, svc2} {
		wg.Add(1)
		go func(svc *Service) {
			defer wg.Done()
			<-start
			_, err := svc.Submit(ctx, SubmitRequest{
				TicketID:            "CO-009",
				SeatID:              "backend-lead",
				BaseGitSHA:          wtInfo.BaseGitSHA,
				SpecVersion:         "v1",
				QACheckCmd:          "go test ./...",
				StagedArtifactOrURL: "https://example.invalid/pr/200",
			})
			results <- err
		}(s)
	}
	close(start)
	wg.Wait()
	close(results)

	var okCount, lockCount int
	for err := range results {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, ErrHandoffLocked):
			lockCount++
		default:
			t.Fatalf("unexpected concurrent Submit error: %v", err)
		}
	}
	if okCount != 1 || lockCount != 1 {
		t.Fatalf("cross-instance concurrent Submit: ok=%d locked=%d, want 1 and 1", okCount, lockCount)
	}
	rows, err := f.store.ListHandoffsByTicket(ctx, "CO-009")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected exactly 1 handoff row in SQLite, got %d", len(rows))
	}
}
