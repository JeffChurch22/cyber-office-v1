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

	// 5. Create an empty orphan unregistered directory inside .worktrees/ from a mid-create crash.
	orphanDir := filepath.Join(f.local, ".worktrees", "crashed-orphan")
	if err := os.MkdirAll(orphanDir, 0o755); err != nil {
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

func TestBaseBranch_RejectsNonLocalRefsAndVerifiesLocalBranchMoved(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// 1. NewService rejects non-local refs as DefaultBaseBranch.
	badBranches := []string{"HEAD", "head", "@", "origin/main", "refs/heads/main", "refs/remotes/origin/main", "remotes/origin/main"}
	for _, b := range badBranches {
		if _, err := NewService(Config{
			RepoRoot:          f.local,
			Store:             f.store,
			ScriptsDir:        f.scriptsDir,
			DefaultBaseBranch: b,
			Env:               f.env,
		}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("NewService(DefaultBaseBranch=%q) err = %v, want ErrInvalidConfig", b, err)
		}
		if _, err := f.svc.CreateWorktree(ctx, "CO-009", b, "backend-lead"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("CreateWorktree(baseBranch=%q) err = %v, want ErrInvalidInput", b, err)
		}
	}

	// 2. Prepare a valid approved handoff on CO-009.
	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wt.Path, "local_base.txt", "ok\n", "commit")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/201",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-base-check",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatal(err)
	}

	// Add a non-origin remote ref "upstream/main" to verify non-existent local refs fail closed too.
	f.git(f.local, "update-ref", "refs/remotes/upstream/main", f.baseSHA)

	for _, b := range append(badBranches, "upstream/main") {
		if _, err := f.svc.MergeIfApproved(ctx, "CO-009", WithBaseBranch(b)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("MergeIfApproved(WithBaseBranch=%q) err = %v, want ErrInvalidInput", b, err)
		}
	}

	// Confirm main did not move and handoff is still submitted.
	if mainHead := f.git(f.local, "rev-parse", "refs/heads/main"); mainHead != f.baseSHA {
		t.Fatalf("refs/heads/main moved to %s after rejected non-local merges", mainHead)
	}
	hRow, err := f.store.GetHandoff(ctx, sub.Handoff.ID)
	if err != nil || hRow.Status != "submitted" {
		t.Fatalf("handoff status = %q (err=%v), want submitted", hRow.Status, err)
	}

	// 3. Valid local branch "main" still succeeds and advances refs/heads/main to MergeCommitSHA.
	res, err := f.svc.MergeIfApproved(ctx, "CO-009", WithBaseBranch("main"))
	if err != nil {
		t.Fatalf("MergeIfApproved(main): %v", err)
	}
	if got := f.git(f.local, "rev-parse", "refs/heads/main"); got != res.MergeCommitSHA {
		t.Fatalf("refs/heads/main = %q, want MergeCommitSHA %q", got, res.MergeCommitSHA)
	}
}

func TestCreateWorktree_PreservesUnmergedBranchAndRejectsDuplicateWorktree(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// Case A: Worktree directory vanished after crash while spec/CO-009 holds unmerged commits.
	wt009, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-009): %v", err)
	}
	unmergedSHA := f.commitFile(wt009.Path, "unmerged.txt", "precious work\n", "unmerged builder commit")
	if err := os.RemoveAll(wt009.Path); err != nil {
		t.Fatal(err)
	}
	f.git(f.local, "worktree", "prune")

	_, err = f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if !errors.Is(err, ErrWorktreeExists) {
		t.Fatalf("CreateWorktree(vanished wt with unmerged branch) err = %v, want ErrWorktreeExists", err)
	}
	if got := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009"); got != unmergedSHA {
		t.Fatalf("spec/CO-009 = %q after refused CreateWorktree, want preserved %q", got, unmergedSHA)
	}

	// Case B: Existing worktree with advanced commits must not be mislabeled as BaseGitSHA
	// or emit a duplicate worktree.created event.
	f.seedTicket("CO-010", "main")
	wt010, err := f.svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-010): %v", err)
	}
	f.commitFile(wt010.Path, "advanced.txt", "advanced\n", "advanced commit")

	countCreated := func() int {
		events, err := f.store.EventsSinceSeq(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, ev := range events {
			if ev.EventType == "worktree.created" && ev.EntityID == "CO-010" {
				n++
			}
		}
		return n
	}
	if before := countCreated(); before != 1 {
		t.Fatalf("initial worktree.created count = %d, want 1", before)
	}

	_, err = f.svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if !errors.Is(err, ErrWorktreeExists) {
		t.Fatalf("CreateWorktree(existing worktree) err = %v, want ErrWorktreeExists", err)
	}
	if after := countCreated(); after != 1 {
		t.Fatalf("worktree.created count after duplicate CreateWorktree = %d, want 1", after)
	}
}

func TestCleanupWorktrees_PreservesLiveOwnerQAPastLeaseTTL(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	alive := true
	f.svc.now = func() time.Time { return now }
	f.svc.isProcessAlive = func(int) bool { return alive }

	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	f.commitFile(wt.Path, "long_qa.txt", "run\n", "long qa run")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/202",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	qaWT, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
	if err != nil {
		t.Fatalf("PrepareQAWorktree: %v", err)
	}

	// Advance clock well past the default 30m lease TTL while owner PID is still alive.
	now = now.Add(2 * time.Hour)
	if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
		t.Fatalf("CleanupWorktrees(live owner past TTL): %v", err)
	}
	if _, err := os.Stat(qaWT.Path); err != nil {
		t.Fatalf("active QA worktree %q deleted while owner PID still alive (past TTL): %v", qaWT.Path, err)
	}

	// Once owner PID exits, CleanupWorktrees reaps the leftover QA worktree cleanly.
	alive = false
	if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
		t.Fatalf("CleanupWorktrees(dead owner): %v", err)
	}
	if _, err := os.Stat(qaWT.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale QA worktree %q still exists after owner PID died: %v", qaWT.Path, err)
	}
}

func TestQARemovalAndCleanup_RequireConfirmedQAIdentityMetadata(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	qaDir := filepath.Join(f.local, ".worktrees", ".qa")
	if err := os.MkdirAll(qaDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Unregistered non-worktree dir inside .qa/ must be rejected by RemoveQAWorktree.
	unregDir := filepath.Join(qaDir, "not-a-qa-worktree")
	if err := os.MkdirAll(unregDir, 0o755); err != nil {
		t.Fatal(err)
	}
	unregFile := filepath.Join(unregDir, "keep.txt")
	if err := os.WriteFile(unregFile, []byte("important\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveQAWorktree(ctx, unregDir); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RemoveQAWorktree(unregistered dir) err = %v, want ErrInvalidInput", err)
	}
	if data, err := os.ReadFile(unregFile); err != nil || string(data) != "important\n" {
		t.Fatalf("unregistered dir in .qa/ was deleted or modified: data=%q err=%v", string(data), err)
	}

	// 2. Registered detached worktree with missing co-qa-worktree.json must be rejected by RemoveQAWorktree.
	manual1 := filepath.Join(qaDir, "manual-detached-1")
	f.git(f.local, "worktree", "add", "--quiet", "--detach", manual1, f.baseSHA)
	if err := f.svc.RemoveQAWorktree(ctx, manual1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RemoveQAWorktree(missing metadata) err = %v, want ErrInvalidInput", err)
	}
	if _, err := os.Stat(manual1); err != nil {
		t.Fatalf("manual detached worktree %q deleted despite missing QA metadata: %v", manual1, err)
	}

	// 3. Registered detached worktree with corrupt co-qa-worktree.json must be rejected by both RemoveQAWorktree and CleanupWorktrees.
	manualCorrupt := filepath.Join(qaDir, "manual-detached-corrupt")
	f.git(f.local, "worktree", "add", "--quiet", "--detach", manualCorrupt, f.baseSHA)
	wtGitDir, err := f.svc.gitDir(ctx, manualCorrupt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, qaLeaseFileName), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveQAWorktree(ctx, manualCorrupt); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RemoveQAWorktree(corrupt metadata) err = %v, want ErrInvalidInput", err)
	}

	// 4. CleanupWorktrees must preserve both unverified detached worktrees (missing and corrupt lease).
	manual2 := filepath.Join(qaDir, "manual-detached-2")
	f.git(f.local, "worktree", "add", "--quiet", "--detach", manual2, f.baseSHA)

	if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
		t.Fatalf("CleanupWorktrees: %v", err)
	}
	for _, keep := range []string{manual1, manualCorrupt, manual2} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("CleanupWorktrees deleted unverified detached worktree %q without valid QA metadata: %v", keep, err)
		}
	}
}

func TestCleanupWorktrees_PreservesLockedBuilderAndNonEmptyUnregisteredDirs(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// 1. Merged builder worktree that is explicitly locked via `git worktree lock`.
	wtLocked, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-009): %v", err)
	}
	f.commitFile(wtLocked.Path, "locked.txt", "locked\n", "locked commit")
	subLocked, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wtLocked.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/203",
	})
	if err != nil {
		t.Fatalf("Submit(CO-009): %v", err)
	}
	if _, err := f.store.UpdateHandoffStatus(ctx, subLocked.Handoff.ID, "merged", "merge-service"); err != nil {
		t.Fatal(err)
	}
	f.git(f.local, "worktree", "lock", wtLocked.Path)

	// 2. Unregistered directory in .worktrees/ holding uncommitted user work.
	recoveredDir := filepath.Join(f.local, ".worktrees", "CO-999-recovered")
	if err := os.MkdirAll(recoveredDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wipPath := filepath.Join(recoveredDir, "wip.go")
	if err := os.WriteFile(wipPath, []byte("package wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Unregistered non-empty dir inside .worktrees/.qa/.
	qaUnreg := filepath.Join(f.local, ".worktrees", ".qa", "unregistered-notes")
	if err := os.MkdirAll(qaUnreg, 0o755); err != nil {
		t.Fatal(err)
	}
	qaNote := filepath.Join(qaUnreg, "notes.txt")
	if err := os.WriteFile(qaNote, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Empty orphan directory inside .worktrees/ (safe to clean).
	emptyOrphan := filepath.Join(f.local, ".worktrees", "empty-leftover")
	if err := os.MkdirAll(emptyOrphan, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
		t.Fatalf("CleanupWorktrees: %v", err)
	}

	// Locked builder worktree must survive.
	if _, err := os.Stat(wtLocked.Path); err != nil {
		t.Fatalf("locked merged builder worktree %q was deleted: %v", wtLocked.Path, err)
	}
	// Non-empty unregistered directories must survive.
	if data, err := os.ReadFile(wipPath); err != nil || string(data) != "package wip\n" {
		t.Fatalf("unregistered dir %q wip.go lost: data=%q err=%v", recoveredDir, string(data), err)
	}
	if data, err := os.ReadFile(qaNote); err != nil || string(data) != "keep\n" {
		t.Fatalf("unregistered .qa dir %q notes.txt lost: data=%q err=%v", qaUnreg, string(data), err)
	}
	// Empty orphan dir must be cleaned up.
	if _, err := os.Stat(emptyOrphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty orphan dir %q was not cleaned up (statErr=%v)", emptyOrphan, err)
	}
}

func TestSubmit_RecoversFromCrashedIncompleteSubmission(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// Scenario A: Crash after store.SubmitHandoff committed status='submitted'
	// and before handoff.yaml was written to disk.
	wt009, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-009): %v", err)
	}
	sha009 := f.commitFile(wt009.Path, "crash_submit.txt", "v1\n", "commit")
	if _, _, err := f.store.SubmitHandoff(ctx, store.Handoff{
		ID:                  "hoff-crashed-db",
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt009.BaseGitSHA,
		HeadSHA:             sha009,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/204",
		DiffStat:            "crash_submit.txt | 1 +",
		HandoffPath:         ".office/handoff/CO-009/handoff.yaml",
		Status:              "submitted",
	}, "backend-lead"); err != nil {
		t.Fatalf("simulate crashed DB commit: %v", err)
	}

	// Before recovery, PrepareQAWorktree still fails closed because handoff.yaml is missing.
	if _, err := f.svc.PrepareQAWorktree(ctx, "hoff-crashed-db"); err == nil {
		t.Fatalf("PrepareQAWorktree succeeded with missing handoff.yaml; want fail-closed error")
	}

	// Retrying Submit reconciles the incomplete crashed submission and writes handoff.yaml.
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt009.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/204",
	})
	if err != nil {
		t.Fatalf("Submit recovery after crashed DB-only commit failed: %v", err)
	}
	onDisk, err := ReadManifest(sub.ManifestPath)
	if err != nil {
		t.Fatalf("ReadManifest after recovery: %v", err)
	}
	if onDisk.HandoffID != sub.Handoff.ID || onDisk.HeadSHA != sha009 {
		t.Fatalf("recovered manifest mismatch: %+v vs row %+v", onDisk, sub.Handoff)
	}
	qaWT, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
	if err != nil {
		t.Fatalf("PrepareQAWorktree after recovery failed: %v", err)
	}
	if err := f.svc.RemoveQAWorktree(ctx, qaWT.Path); err != nil {
		t.Fatalf("RemoveQAWorktree: %v", err)
	}

	// Now that handoff.yaml is present and valid, another Submit MUST be rejected as locked.
	if _, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt009.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/204",
	}); !errors.Is(err, ErrHandoffLocked) {
		t.Fatalf("Submit after completed recovery err = %v, want ErrHandoffLocked", err)
	}

	// Scenario B: Orphan handoff.yaml exists on disk with no active DB row.
	f.seedTicket("CO-010", "main")
	wt010, err := f.svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-010): %v", err)
	}
	sha010 := f.commitFile(wt010.Path, "orphan_manifest.txt", "v1\n", "orphan commit")
	orphanTray := filepath.Join(f.local, ".office", "handoff", "CO-010")
	if err := os.MkdirAll(orphanTray, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanTray, "handoff.yaml"), []byte("ticket_id: CO-010\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub010, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-010",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt010.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/205",
	})
	if err != nil {
		t.Fatalf("Submit with orphan manifest on disk failed: %v", err)
	}
	if sub010.Handoff.HeadSHA != sha010 {
		t.Fatalf("sub010.Handoff.HeadSHA = %q, want %q", sub010.Handoff.HeadSHA, sha010)
	}
	archivePath := filepath.Join(orphanTray, "handoff-orphan-"+sub010.Handoff.ID+".yaml")
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("expected archived orphan manifest at %q: %v", archivePath, err)
	}
}

func TestManifestIntegrity_RejectsSymlinkedOfficeParentDirectory(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	// Open a store outside <repo>/.office so we can replace <repo>/.office with a symlink cleanly.
	extDB := filepath.Join(f.root, "external-office.db")
	st, err := store.Open(ctx, extDB)
	if err != nil {
		t.Fatalf("open external store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active",
	}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID: "qa-verifier", Role: "qa_verifier", Department: "Quality", Kind: "permanent", Status: "active",
	}, "system"); err != nil {
		t.Fatal(err)
	}
	for _, tid := range []string{"CO-009", "CO-010"} {
		if _, err := st.CreateTicket(ctx, store.Ticket{
			ID: tid, Title: "Ticket " + tid, Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main",
		}, "boss"); err != nil {
			t.Fatal(err)
		}
	}

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             st,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	wt009, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha009 := f.commitFile(wt009.Path, "symparent.txt", "ok\n", "commit")
	sub, err := svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt009.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/206",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := st.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-sym-parent",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha009,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatal(err)
	}

	// Close fixture's default store (which opened f.local/.office/office.db) before moving .office.
	_ = f.store.Close()
	officeDir := filepath.Join(f.local, ".office")
	outsideOffice := filepath.Join(f.root, "outside-office")
	if err := os.Rename(officeDir, outsideOffice); err != nil {
		t.Fatalf("move .office outside repo: %v", err)
	}
	if err := os.Symlink(outsideOffice, officeDir); err != nil {
		t.Fatalf("symlink .office: %v", err)
	}

	// PrepareQAWorktree and MergeIfApproved must reject the symlinked .office ancestor.
	if _, err := svc.PrepareQAWorktree(ctx, sub.Handoff.ID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("PrepareQAWorktree(symlinked .office) err = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.MergeIfApproved(ctx, "CO-009"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("MergeIfApproved(symlinked .office) err = %v, want ErrInvalidInput", err)
	}

	// Submit on another ticket must also reject the symlinked .office ancestor without writing outside.
	wt010, err := svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-010): %v", err)
	}
	f.commitFile(wt010.Path, "sym010.txt", "ok\n", "commit")
	if _, err := svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-010",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt010.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/207",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Submit(symlinked .office) err = %v, want ErrInvalidInput", err)
	}
	if _, err := os.Stat(filepath.Join(outsideOffice, "handoff", "CO-010")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Submit wrote through symlinked .office into outside dir (statErr=%v)", err)
	}
}

func TestRunGitAndRunScript_PreserveContextErrOnMidRunCancel(t *testing.T) {
	f := newHandoffFixture(t)

	// 1. Mid-run deadline cancellation in runGit must preserve context.DeadlineExceeded.
	ctxGit, cancelGit := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancelGit()
	_, _, err := f.svc.runGit(ctxGit, f.local, nil, "-c", "alias.hang=!sleep 1", "hang")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("runGit mid-run cancel err = %v, want errors.Is(_, context.DeadlineExceeded)", err)
	}

	// 2. Mid-run deadline cancellation in runScript must preserve context.DeadlineExceeded.
	tmpScripts := t.TempDir()
	for _, name := range []string{"worktree-create.sh", "worktree-merge.sh"} {
		raw, readErr := os.ReadFile(filepath.Join(f.scriptsDir, name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err := os.WriteFile(filepath.Join(tmpScripts, name), raw, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tmpScripts, "slow.sh"), []byte("#!/bin/bash\nsleep 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        tmpScripts,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctxScript, cancelScript := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancelScript()
	_, _, err = svc.runScript(ctxScript, "slow.sh", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("runScript mid-run cancel err = %v, want errors.Is(_, context.DeadlineExceeded)", err)
	}
}

func TestWorktreeMergeScript_AtomicCompareAndDeleteProtectsConcurrentBranchAdvance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX bash git-shim race harness runs on Linux/macOS")
	}

	runRaceCase := func(t *testing.T, triggerOn string) {
		t.Helper()
		f := newHandoffFixture(t)
		ctx := context.Background()

		wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		approvedSHA := f.commitFile(wtInfo.Path, "approved.txt", "approved\n", "approved commit")

		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatalf("LookPath git: %v", err)
		}
		shimDir := t.TempDir()
		markerFile := filepath.Join(shimDir, "raced.marker")
		shimPath := filepath.Join(shimDir, "git")
		// Trigger a clean builder commit right before cleanup or right before
		// atomic `git update-ref -d` so both the worktree check AND the atomic
		// compare-and-delete ref guard are exercised deterministically.
		var matchExpr string
		if triggerOn == "update-ref" {
			matchExpr = `[ "$1" = "update-ref" ] && [ "$2" = "--no-deref" ] && [ "$3" = "-d" ]`
		} else {
			matchExpr = `[ "$1" = "rev-parse" ] && [ "$4" = "refs/heads/spec/CO-009^{commit}" ]`
		}
		shimScript := "#!/bin/bash\n" +
			"REAL_GIT=\"" + realGit + "\"\n" +
			"WT_DIR=\"" + wtInfo.Path + "\"\n" +
			"MARKER=\"" + markerFile + "\"\n" +
			"if " + matchExpr + " && [ ! -f \"$MARKER\" ]; then\n" +
			"  touch \"$MARKER\"\n" +
			"  if [ \"" + triggerOn + "\" = \"update-ref\" ]; then\n" +
			"    TREE=$(\"$REAL_GIT\" rev-parse refs/heads/spec/CO-009^{tree})\n" +
			"    NEW_COMMIT=$(printf 'concurrent ref advance\\n' | \"$REAL_GIT\" commit-tree \"$TREE\" -p refs/heads/spec/CO-009)\n" +
			"    \"$REAL_GIT\" update-ref refs/heads/spec/CO-009 \"$NEW_COMMIT\"\n" +
			"    exec \"$REAL_GIT\" \"$@\"\n" +
			"  else\n" +
			"    OUT=$(\"$REAL_GIT\" \"$@\")\n" +
			"    RC=$?\n" +
			"    printf 'raced\\n' > \"$WT_DIR/raced.txt\"\n" +
			"    \"$REAL_GIT\" -C \"$WT_DIR\" add raced.txt >/dev/null 2>&1\n" +
			"    \"$REAL_GIT\" -C \"$WT_DIR\" commit --quiet -m 'concurrent builder commit' >/dev/null 2>&1\n" +
			"    printf '%s\\n' \"$OUT\"\n" +
			"    exit $RC\n" +
			"  fi\n" +
			"fi\n" +
			"exec \"$REAL_GIT\" \"$@\"\n"
		if err := os.WriteFile(shimPath, []byte(shimScript), 0o755); err != nil {
			t.Fatal(err)
		}

		var curPath string
		for _, kv := range f.env {
			if strings.HasPrefix(kv, "PATH=") {
				curPath = strings.TrimPrefix(kv, "PATH=")
				break
			}
		}
		_, stderr, err := f.svc.runScript(ctx, "worktree-merge.sh", []string{
			"PATH=" + shimDir + string(os.PathListSeparator) + curPath,
			"KAIRON_WORKTREES_DIR=" + f.svc.worktreesDirForScript(),
			"KAIRON_MERGE_SHA=" + approvedSHA,
		}, "CO-009")
		if err != nil {
			t.Fatalf("worktree-merge.sh failed: %v (%s)", err, stderr)
		}

		if _, err := os.Stat(markerFile); err != nil {
			t.Fatalf("race shim (%s) did not trigger: %v", triggerOn, err)
		}
		if p2 := f.git(f.local, "rev-parse", "HEAD^2"); p2 != approvedSHA {
			t.Fatalf("HEAD^2 = %q, want approvedSHA %q", p2, approvedSHA)
		}
		if _, err := os.Stat(filepath.Join(f.local, "raced.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("raced.txt leaked onto main (statErr=%v)", err)
		}
		if triggerOn != "update-ref" {
			if _, err := os.Stat(filepath.Join(wtInfo.Path, "raced.txt")); err != nil {
				t.Fatalf("concurrently advanced builder worktree deleted (%s): %v", triggerOn, err)
			}
		}
		racedHead := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009")
		if racedHead == approvedSHA {
			t.Fatalf("expected spec/CO-009 to be preserved at advanced commit, got %q", racedHead)
		}
	}

	t.Run("advance after initial SHA check", func(t *testing.T) { runRaceCase(t, "rev-parse") })
	t.Run("advance right before worktree remove stays on branch", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		approvedSHA := f.commitFile(wtInfo.Path, "approved.txt", "approved\n", "approved commit")

		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatalf("LookPath git: %v", err)
		}
		shimDir := t.TempDir()
		markerFile := filepath.Join(shimDir, "raced-before-remove.marker")
		racedSHAFile := filepath.Join(shimDir, "raced-sha.txt")
		shimPath := filepath.Join(shimDir, "git")
		// Inject a clean concurrent builder commit right before `git worktree remove`.
		// Because refs/heads/spec/CO-009 must stay attached until after worktree removal,
		// the commit must advance refs/heads/spec/CO-009 and survive atomic compare-and-delete.
		shimScript := "#!/bin/bash\n" +
			"REAL_GIT=\"" + realGit + "\"\n" +
			"WT_DIR=\"" + wtInfo.Path + "\"\n" +
			"MARKER=\"" + markerFile + "\"\n" +
			"SHA_FILE=\"" + racedSHAFile + "\"\n" +
			"if [ \"$1\" = \"worktree\" ] && [ \"$2\" = \"remove\" ] && [ ! -f \"$MARKER\" ]; then\n" +
			"  touch \"$MARKER\"\n" +
			"  printf 'raced-before-remove\\n' > \"$WT_DIR/raced.txt\"\n" +
			"  \"$REAL_GIT\" -C \"$WT_DIR\" add raced.txt >/dev/null 2>&1\n" +
			"  \"$REAL_GIT\" -C \"$WT_DIR\" commit --quiet -m 'concurrent builder commit before remove' >/dev/null 2>&1\n" +
			"  \"$REAL_GIT\" -C \"$WT_DIR\" rev-parse HEAD > \"$SHA_FILE\" 2>/dev/null\n" +
			"fi\n" +
			"exec \"$REAL_GIT\" \"$@\"\n"
		if err := os.WriteFile(shimPath, []byte(shimScript), 0o755); err != nil {
			t.Fatal(err)
		}

		var curPath string
		for _, kv := range f.env {
			if strings.HasPrefix(kv, "PATH=") {
				curPath = strings.TrimPrefix(kv, "PATH=")
				break
			}
		}
		_, stderr, err := f.svc.runScript(ctx, "worktree-merge.sh", []string{
			"PATH=" + shimDir + string(os.PathListSeparator) + curPath,
			"KAIRON_WORKTREES_DIR=" + f.svc.worktreesDirForScript(),
			"KAIRON_MERGE_SHA=" + approvedSHA,
		}, "CO-009")
		if err != nil {
			t.Fatalf("worktree-merge.sh failed: %v (%s)", err, stderr)
		}
		if _, err := os.Stat(markerFile); err != nil {
			t.Fatalf("race shim (before worktree remove) did not trigger: %v", err)
		}
		rawRacedSHA, err := os.ReadFile(racedSHAFile)
		if err != nil {
			t.Fatalf("read raced commit SHA: %v", err)
		}
		racedSHA := strings.TrimSpace(string(rawRacedSHA))
		if racedSHA == "" || racedSHA == approvedSHA {
			t.Fatalf("expected distinct raced commit SHA, got %q", racedSHA)
		}
		if p2 := f.git(f.local, "rev-parse", "HEAD^2"); p2 != approvedSHA {
			t.Fatalf("HEAD^2 = %q, want approvedSHA %q", p2, approvedSHA)
		}
		if _, err := os.Stat(filepath.Join(f.local, "raced.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("raced.txt leaked onto main (statErr=%v)", err)
		}
		branchTip, branchStderr, branchErr := f.run(f.local, "git", "rev-parse", "--verify", "--quiet", "refs/heads/spec/CO-009^{commit}")
		if branchErr != nil {
			t.Fatalf("refs/heads/spec/CO-009 was deleted, orphaning concurrent commit %s (%s)", racedSHA, strings.TrimSpace(branchStderr))
		}
		if strings.TrimSpace(branchTip) != racedSHA {
			t.Fatalf("refs/heads/spec/CO-009 = %q, want concurrent commit %q", strings.TrimSpace(branchTip), racedSHA)
		}
	})
	t.Run("advance right before atomic update-ref -d", func(t *testing.T) { runRaceCase(t, "update-ref") })

	t.Run("locked worktree restores branch and preserves worktree", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()
		wtInfo, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatal(err)
		}
		approvedSHA := f.commitFile(wtInfo.Path, "locked_merge.txt", "ok\n", "commit")
		f.git(f.local, "worktree", "lock", wtInfo.Path)

		_, stderr, err := f.svc.runScript(ctx, "worktree-merge.sh", []string{
			"KAIRON_WORKTREES_DIR=" + f.svc.worktreesDirForScript(),
			"KAIRON_MERGE_SHA=" + approvedSHA,
		}, "CO-009")
		if err != nil {
			t.Fatalf("worktree-merge.sh(locked wt) failed: %v (%s)", err, stderr)
		}
		if _, err := os.Stat(wtInfo.Path); err != nil {
			t.Fatalf("locked worktree was removed: %v", err)
		}
		if got := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009"); got != approvedSHA {
			t.Fatalf("spec/CO-009 was not restored after locked worktree removal declined: got %q, want %q", got, approvedSHA)
		}
		if ref := f.git(wtInfo.Path, "symbolic-ref", "HEAD"); ref != "refs/heads/spec/CO-009" {
			t.Fatalf("locked worktree HEAD = %q, want re-attached refs/heads/spec/CO-009", ref)
		}
	})
}

func TestSubmit_ReconcilesCrashedIncompleteOnInMemoryStoreAndPreservesArchiveProvenance(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	memStore, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open :memory: store: %v", err)
	}
	t.Cleanup(func() { _ = memStore.Close() })
	if _, err := memStore.UpsertSeat(ctx, store.Seat{
		ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active",
	}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := memStore.CreateTicket(ctx, store.Ticket{
		ID: "CO-009", Title: "InMemory Recovery", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main",
	}, "boss"); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             memStore,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	wt, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha1 := f.commitFile(wt.Path, "r1.txt", "v1\n", "v1")
	sub1, err := svc.Submit(ctx, SubmitRequest{
		HandoffID:           "h-1",
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/301",
	})
	if err != nil {
		t.Fatalf("Submit h-1: %v", err)
	}
	if _, err := memStore.UpdateHandoffStatus(ctx, "h-1", "qa_failed", "qa-verifier"); err != nil {
		t.Fatalf("mark h-1 qa_failed: %v", err)
	}

	// Simulate crashed h-2: SQLite supersedes h-1 and inserts h-2 as submitted,
	// but disk handoff.yaml still holds h-1's manifest.
	sha2 := f.commitFile(wt.Path, "r2.txt", "v2\n", "v2")
	if _, _, err := memStore.SubmitHandoff(ctx, store.Handoff{
		ID:                  "h-2-crashed",
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		HeadSHA:             sha2,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/301",
		DiffStat:            "r2.txt | 1 +",
		HandoffPath:         ".office/handoff/CO-009/handoff.yaml",
		Status:              "submitted",
	}, "backend-lead"); err != nil {
		t.Fatalf("simulate crashed h-2 DB commit: %v", err)
	}

	// Submit h-3 on :memory: store must not deadlock and must archive h-1 under handoff-h-1.yaml.
	submitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sub3, err := svc.Submit(submitCtx, SubmitRequest{
		HandoffID:           "h-3",
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/301",
	})
	if err != nil {
		t.Fatalf("Submit h-3 recovery on :memory: store failed: %v", err)
	}
	if sub3.Handoff.ID != "h-3" || sub3.Handoff.HeadSHA != sha2 {
		t.Fatalf("unexpected sub3: %+v", sub3.Handoff)
	}

	trayDir := filepath.Dir(sub1.ManifestPath)
	h1Archive, err := ReadManifest(filepath.Join(trayDir, "handoff-h-1.yaml"))
	if err != nil {
		t.Fatalf("expected h-1 manifest archived at handoff-h-1.yaml: %v", err)
	}
	if h1Archive.HandoffID != "h-1" || h1Archive.HeadSHA != sha1 {
		t.Fatalf("handoff-h-1.yaml content = %+v, want h-1 at %s", h1Archive, sha1)
	}
	if _, err := os.Stat(filepath.Join(trayDir, "handoff-h-2-crashed.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("h-1 manifest was misfiled under handoff-h-2-crashed.yaml (statErr=%v)", err)
	}

	// Also verify ticket-level CEO override (empty handoff_id) blocks superseding an incomplete submitted row.
	if _, err := memStore.CreateTicket(ctx, store.Ticket{
		ID: "CO-010", Title: "Ticket-level CEO Override Guard", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main",
	}, "boss"); err != nil {
		t.Fatal(err)
	}
	wt010, err := svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree CO-010: %v", err)
	}
	sha010 := f.commitFile(wt010.Path, "ovr.txt", "ovr\n", "ovr commit")
	if _, _, err := memStore.SubmitHandoff(ctx, store.Handoff{
		ID:                  "h-010-crashed",
		TicketID:            "CO-010",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt010.BaseGitSHA,
		HeadSHA:             sha010,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/302",
		DiffStat:            "ovr.txt | 1 +",
		HandoffPath:         ".office/handoff/CO-010/handoff.yaml",
		Status:              "submitted",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RecordCEOOverride(ctx, CEOOverrideRequest{
		ID:       "ovr-ticket-level",
		TicketID: "CO-010",
		HeadSHA:  sha010,
		Actor:    "ceo",
		Reason:   "Ticket-level CEO override with empty handoff_id",
	}); err != nil {
		t.Fatalf("RecordCEOOverride: %v", err)
	}
	if _, err := svc.Submit(ctx, SubmitRequest{
		HandoffID:           "h-010-resubmit",
		TicketID:            "CO-010",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt010.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/302",
	}); !errors.Is(err, ErrHandoffLocked) {
		t.Fatalf("Submit with ticket-level CEO override err = %v, want ErrHandoffLocked", err)
	}
}

func TestMergeIfApproved_AtomicAgainstConcurrentQAFailAndSupersede(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX bash merge wrapper harness runs on Linux/macOS")
	}

	f := newHandoffFixture(t)
	ctx := context.Background()

	// Wrap worktree-merge.sh so we deterministically fire a concurrent
	// store.RecordQAVerdict(FAIL) while the merge script is running.
	tmpScripts := t.TempDir()
	for _, name := range []string{"worktree-create.sh", "worktree-merge.sh"} {
		raw, err := os.ReadFile(filepath.Join(f.scriptsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		target := name
		if name == "worktree-merge.sh" {
			target = "worktree-merge-real.sh"
		}
		if err := os.WriteFile(filepath.Join(tmpScripts, target), raw, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	startedFile := filepath.Join(tmpScripts, "merge-started")
	wrapper := "#!/bin/bash\n" +
		"touch \"" + startedFile + "\"\n" +
		"sleep 0.5\n" +
		"exec \"" + filepath.Join(tmpScripts, "worktree-merge-real.sh") + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(tmpScripts, "worktree-merge.sh"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        tmpScripts,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	wt, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wt.Path, "atomic_merge.txt", "ok\n", "atomic merge commit")
	sub, err := svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/303",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-atomic",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict PASS: %v", err)
	}

	// Start MergeIfApproved; once the merge script has entered, concurrently:
	// 1. Write an unrelated event on a second SQLite handle with a tight deadline
	//    (must succeed immediately — no global SQLite write lock held across Git).
	// 2. Submit a handoff on an unrelated ticket CO-010 (must succeed immediately).
	// 3. Attempt RecordQAVerdict(FAIL) for the same handoff (must fail fast with ErrConflict).
	// 4. Attempt SubmitHandoff for the same ticket CO-009 (must fail fast with ErrConflict).
	// 5. Attempt a second MergeIfApproved via another Service instance (must fail fast with ErrHandoffLocked).
	f.seedTicket("CO-010", "main")
	st2, err := store.Open(ctx, f.store.Path())
	if err != nil {
		t.Fatalf("open second store handle: %v", err)
	}
	t.Cleanup(func() { _ = st2.Close() })

	svc2, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             st2,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService(svc2): %v", err)
	}

	type concurrentResults struct {
		unrelatedEventErr  error
		unrelatedSubmitErr error
		sameFailErr        error
		sameSubmitErr      error
		sameMergeErr       error
	}
	resCh := make(chan concurrentResults, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, statErr := os.Stat(startedFile); statErr == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		fastCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()

		var cr concurrentResults
		_, cr.unrelatedEventErr = st2.AppendEvent(fastCtx, "heartbeat.ping", "daemon", "daemon-1", "daemon", map[string]string{"ok": "true"})
		_, _, cr.unrelatedSubmitErr = st2.SubmitHandoff(fastCtx, store.Handoff{
			ID: "h-other-ticket", TicketID: "CO-010", SeatID: "backend-lead",
			BaseGitSHA: f.baseSHA, HeadSHA: sha, Status: "submitted",
		}, "backend-lead")
		_, cr.sameFailErr = st2.RecordQAVerdict(fastCtx, store.QAVerdict{
			ID:             "v-fail-concurrent",
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        sha,
			Verdict:        "FAIL",
			ReviewerSeatID: "qa-verifier",
			Summary:        "concurrent veto during merge",
		}, "qa-verifier")
		_, _, cr.sameSubmitErr = st2.SubmitHandoff(fastCtx, store.Handoff{
			ID: "h-same-ticket-race", TicketID: "CO-009", SeatID: "backend-lead",
			BaseGitSHA: wt.BaseGitSHA, HeadSHA: sha, Status: "submitted",
		}, "backend-lead")
		_, cr.sameMergeErr = svc2.MergeIfApproved(fastCtx, "CO-009")
		resCh <- cr
	}()

	_, mergeErr := svc.MergeIfApproved(ctx, "CO-009")
	cr := <-resCh

	if mergeErr != nil {
		t.Fatalf("MergeIfApproved unexpectedly failed: %v", mergeErr)
	}
	if cr.unrelatedEventErr != nil {
		t.Fatalf("unrelated AppendEvent during active merge blocked/failed: %v", cr.unrelatedEventErr)
	}
	if cr.unrelatedSubmitErr != nil {
		t.Fatalf("unrelated ticket SubmitHandoff during active merge blocked/failed: %v", cr.unrelatedSubmitErr)
	}
	if !errors.Is(cr.sameFailErr, store.ErrConflict) {
		t.Fatalf("concurrent RecordQAVerdict(FAIL) during active merge err = %v, want store.ErrConflict", cr.sameFailErr)
	}
	if !errors.Is(cr.sameSubmitErr, store.ErrConflict) {
		t.Fatalf("concurrent SubmitHandoff(same ticket) during active merge err = %v, want store.ErrConflict", cr.sameSubmitErr)
	}
	if !errors.Is(cr.sameMergeErr, ErrHandoffLocked) {
		t.Fatalf("concurrent MergeIfApproved(same ticket) during active merge err = %v, want ErrHandoffLocked", cr.sameMergeErr)
	}

	// Verify NO FAIL verdict exists alongside the merged handoff.
	verdicts, err := f.store.ListQAVerdictsByTicket(ctx, "CO-009")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range verdicts {
		if v.Verdict == "FAIL" {
			t.Fatalf("FAIL verdict %+v persisted alongside merged handoff %q", v, sub.Handoff.ID)
		}
	}

	// Direct CompleteHandoffMerge must also refuse a superseded handoff row.
	if _, err := f.store.UpdateHandoffStatus(ctx, "h-other-ticket", "superseded", "backend-lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CompleteHandoffMerge(ctx, "h-other-ticket", "CO-010", "merge-service", nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("CompleteHandoffMerge(superseded) err = %v, want store.ErrConflict", err)
	}

	// Verify canceled MergeIfApproved releases its merge claim via bounded non-canceled context
	// so subsequent QA FAIL verdicts succeed immediately instead of staying wedged.
	f.seedTicket("CO-011", "main")
	wt011, err := svc.CreateWorktree(ctx, "CO-011", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-011): %v", err)
	}
	sha011 := f.commitFile(wt011.Path, "cancel_claim.txt", "ok\n", "commit")
	sub011, err := svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-011",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt011.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/312",
	})
	if err != nil {
		t.Fatalf("Submit(CO-011): %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID: "v-pass-011", HandoffID: sub011.Handoff.ID, TicketID: "CO-011",
		HeadSHA: sha011, Verdict: "PASS", ReviewerSeatID: "qa-verifier", Summary: "pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict(CO-011): %v", err)
	}
	cancelCtx, cancelMerge := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancelMerge()
	if _, err := svc.MergeIfApproved(cancelCtx, "CO-011"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("MergeIfApproved(canceled mid-merge) err = %v, want context.DeadlineExceeded", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID: "v-fail-after-cancel", HandoffID: sub011.Handoff.ID, TicketID: "CO-011",
		HeadSHA: sha011, Verdict: "FAIL", ReviewerSeatID: "qa-verifier", Summary: "veto after canceled merge",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict(FAIL after canceled merge) failed (merge claim leaked): %v", err)
	}
}

func TestMergeIfApproved_HandlesAlreadyIntegratedHead(t *testing.T) {
	t.Run("fast-forward absorbed into base", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		sha := f.commitFile(wt.Path, "ff_feature.txt", "ff\n", "ff commit")
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/304",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
			ID:             "v-pass-ff",
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        sha,
			Verdict:        "PASS",
			ReviewerSeatID: "qa-verifier",
			Summary:        "pass",
		}, "qa-verifier"); err != nil {
			t.Fatalf("RecordQAVerdict: %v", err)
		}

		// Simulate base branch fast-forwarding directly to the approved commit.
		f.git(f.local, "merge", "--ff-only", sha)

		res, err := f.svc.MergeIfApproved(ctx, "CO-009")
		if err != nil {
			t.Fatalf("MergeIfApproved(FF-absorbed) failed: %v", err)
		}
		if res.MergeCommitSHA != sha || res.HeadSHA != sha {
			t.Fatalf("unexpected FF merge result: %+v", res)
		}
		row, err := f.store.GetHandoff(ctx, sub.Handoff.ID)
		if err != nil || row.Status != "merged" {
			t.Fatalf("handoff status after FF-absorbed merge = (%q, %v), want merged", row.Status, err)
		}
		if _, err := os.Stat(wt.Path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("clean builder worktree %q leaked after FF-absorbed merge (statErr=%v)", wt.Path, err)
		}
		if _, _, err := f.run(f.local, "git", "rev-parse", "--verify", "--quiet", "refs/heads/spec/CO-009^{commit}"); err == nil {
			t.Fatalf("refs/heads/spec/CO-009 leaked after FF-absorbed merge")
		}
		// Confirm CreateWorktree can recreate CO-009 cleanly after retirement.
		if _, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead"); err != nil {
			t.Fatalf("CreateWorktree(CO-009) after FF-absorbed retirement failed: %v", err)
		}
	})

	t.Run("head equals base", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		// No commits beyond base: HEAD == BaseGitSHA.
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			HeadSHA:             wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/305",
			DiffStat:            "0 files changed",
		})
		if err != nil {
			t.Fatalf("Submit(head==base): %v", err)
		}
		if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
			ID:             "v-pass-zero",
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        wt.BaseGitSHA,
			Verdict:        "PASS",
			ReviewerSeatID: "qa-verifier",
			Summary:        "pass",
		}, "qa-verifier"); err != nil {
			t.Fatalf("RecordQAVerdict: %v", err)
		}

		res, err := f.svc.MergeIfApproved(ctx, "CO-009")
		if err != nil {
			t.Fatalf("MergeIfApproved(head==base) failed: %v", err)
		}
		if res.MergeCommitSHA != wt.BaseGitSHA || res.HeadSHA != wt.BaseGitSHA {
			t.Fatalf("unexpected head==base merge result: %+v", res)
		}
		row, err := f.store.GetHandoff(ctx, sub.Handoff.ID)
		if err != nil || row.Status != "merged" {
			t.Fatalf("handoff status after head==base merge = (%q, %v), want merged", row.Status, err)
		}
		if _, err := os.Stat(wt.Path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("clean builder worktree %q leaked after head==base merge (statErr=%v)", wt.Path, err)
		}
		if _, _, err := f.run(f.local, "git", "rev-parse", "--verify", "--quiet", "refs/heads/spec/CO-009^{commit}"); err == nil {
			t.Fatalf("refs/heads/spec/CO-009 leaked after head==base merge")
		}
	})

	t.Run("rejects fast-forward past approved head with unapproved commit", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		approvedSHA := f.commitFile(wt.Path, "approved.txt", "ok\n", "approved commit")
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/309",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
			ID:             "v-pass-ff-unapproved",
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        approvedSHA,
			Verdict:        "PASS",
			ReviewerSeatID: "qa-verifier",
			Summary:        "pass",
		}, "qa-verifier"); err != nil {
			t.Fatalf("RecordQAVerdict: %v", err)
		}

		// Builder adds an unapproved commit on spec/CO-009 and main fast-forwards to it.
		unapprovedSHA := f.commitFile(wt.Path, "unapproved.txt", "unreviewed\n", "unapproved commit")
		f.git(f.local, "merge", "--ff-only", unapprovedSHA)

		_, err = f.svc.MergeIfApproved(ctx, "CO-009")
		if !errors.Is(err, ErrMergeNotApproved) || !errors.Is(err, ErrHeadMismatch) {
			t.Fatalf("MergeIfApproved(FF past approved head) err = %v, want ErrMergeNotApproved + ErrHeadMismatch", err)
		}
		row, getErr := f.store.GetHandoff(ctx, sub.Handoff.ID)
		if getErr != nil || row.Status == "merged" {
			t.Fatalf("handoff must not be marked merged when spec/<ticket> advanced to unapproved commit (status=%q err=%v)", row.Status, getErr)
		}
	})

	t.Run("records active HeadSHA when unrelated commit follows FF on base", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		approvedSHA := f.commitFile(wt.Path, "ff_exact.txt", "ok\n", "approved commit")
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/310",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
			ID:             "v-pass-ff-unrelated",
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        approvedSHA,
			Verdict:        "PASS",
			ReviewerSeatID: "qa-verifier",
			Summary:        "pass",
		}, "qa-verifier"); err != nil {
			t.Fatalf("RecordQAVerdict: %v", err)
		}

		f.git(f.local, "merge", "--ff-only", approvedSHA)
		unrelatedMainSHA := f.commitFile(f.local, "unrelated_main.txt", "other\n", "unrelated commit on main")
		if unrelatedMainSHA == approvedSHA {
			t.Fatalf("expected distinct unrelated main commit")
		}

		res, err := f.svc.MergeIfApproved(ctx, "CO-009")
		if err != nil {
			t.Fatalf("MergeIfApproved(FF + unrelated main commit) failed: %v", err)
		}
		if res.MergeCommitSHA != approvedSHA {
			t.Fatalf("MergeCommitSHA = %q, want exact approvedSHA %q (not unrelated main tip %q)", res.MergeCommitSHA, approvedSHA, unrelatedMainSHA)
		}
		if _, err := os.Stat(wt.Path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("clean builder worktree %q leaked after retirement (statErr=%v)", wt.Path, err)
		}
		if _, _, err := f.run(f.local, "git", "rev-parse", "--verify", "--quiet", "refs/heads/spec/CO-009^{commit}"); err == nil {
			t.Fatalf("refs/heads/spec/CO-009 leaked after retirement")
		}
	})

	t.Run("preserves dirty or locked builder worktree on already-integrated path", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		approvedSHA := f.commitFile(wt.Path, "ff_dirty.txt", "ok\n", "approved commit")
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/311",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
			ID:             "v-pass-ff-dirty",
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        approvedSHA,
			Verdict:        "PASS",
			ReviewerSeatID: "qa-verifier",
			Summary:        "pass",
		}, "qa-verifier"); err != nil {
			t.Fatalf("RecordQAVerdict: %v", err)
		}

		f.git(f.local, "merge", "--ff-only", approvedSHA)
		wipFile := filepath.Join(wt.Path, "wip_untracked.txt")
		if err := os.WriteFile(wipFile, []byte("keep me\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		res, err := f.svc.MergeIfApproved(ctx, "CO-009")
		if err != nil {
			t.Fatalf("MergeIfApproved(FF + dirty worktree) failed: %v", err)
		}
		if res.MergeCommitSHA != approvedSHA {
			t.Fatalf("MergeCommitSHA = %q, want %q", res.MergeCommitSHA, approvedSHA)
		}
		if data, err := os.ReadFile(wipFile); err != nil || string(data) != "keep me\n" {
			t.Fatalf("dirty builder worktree was deleted or modified: data=%q err=%v", string(data), err)
		}
		if got := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009"); got != approvedSHA {
			t.Fatalf("refs/heads/spec/CO-009 = %q, want preserved %q while worktree is dirty", got, approvedSHA)
		}
	})
}

func TestManifestIntegrity_RejectsTamperedStoredMetadataFields(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wt.Path, "meta_tamper.txt", "ok\n", "commit")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/handoff/...",
		StagedArtifactOrURL: "https://example.invalid/pr/306",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-meta",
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
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"tampered qa_check_cmd", func(m *Manifest) { m.QACheckCmd = "true # bypassed" }},
		{"tampered seat_id", func(m *Manifest) { m.SeatID = "other-seat" }},
		{"stripped handoff_id", func(m *Manifest) { m.HandoffID = "" }},
		{"stripped seat_id", func(m *Manifest) { m.SeatID = "" }},
		{"tampered spec_version", func(m *Manifest) { m.SpecVersion = "v999" }},
		{"tampered staged_artifact_or_url", func(m *Manifest) { m.StagedArtifactOrURL = "https://evil.invalid/pr/1" }},
		{"tampered diff_stat", func(m *Manifest) { m.DiffStat = "0 files changed" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tampered := sub.Manifest
			tc.mutate(&tampered)
			raw, err := tampered.MarshalYAML()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(sub.ManifestPath, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID); err == nil {
				t.Fatalf("PrepareQAWorktree accepted %s; want fail-closed error", tc.name)
			}
			if _, err := f.svc.MergeIfApproved(ctx, "CO-009"); err == nil {
				t.Fatalf("MergeIfApproved accepted %s; want fail-closed error", tc.name)
			}
		})
	}

	// Restoring the unmodified manifest passes verification again.
	if err := os.WriteFile(sub.ManifestPath, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	qaWT, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
	if err != nil {
		t.Fatalf("PrepareQAWorktree with restored manifest failed: %v", err)
	}
	if err := f.svc.RemoveQAWorktree(ctx, qaWT.Path); err != nil {
		t.Fatalf("RemoveQAWorktree: %v", err)
	}
}

func TestCreateWorktree_ScriptRefusesExistingBranchWhenGuarded(t *testing.T) {
	t.Run("direct script with KAIRON_REFUSE_EXISTING_BRANCH=1 preserves existing branch", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		// Create an unmerged commit on spec/CO-009, then remove the worktree so
		// only refs/heads/spec/CO-009 remains.
		wt := f.createManualWorktree("CO-009")
		unmergedSHA := f.commitFile(wt, "unmerged.txt", "precious\n", "unmerged builder commit")
		f.git(f.local, "worktree", "remove", wt)

		_, stderr, err := f.svc.runScript(ctx, "worktree-create.sh", []string{
			"KAIRON_BASE_BRANCH=main",
			"KAIRON_WORKTREES_DIR=" + f.svc.worktreesDirForScript(),
			"KAIRON_REFUSE_EXISTING_BRANCH=1",
		}, "CO-009")
		if err == nil {
			t.Fatalf("worktree-create.sh with KAIRON_REFUSE_EXISTING_BRANCH=1 succeeded; want non-zero exit")
		}
		if !strings.Contains(stderr, "already exists") {
			t.Fatalf("stderr = %q, want message about existing branch", stderr)
		}
		if got := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009"); got != unmergedSHA {
			t.Fatalf("refs/heads/spec/CO-009 = %q, want preserved unmerged commit %q", got, unmergedSHA)
		}
	})

	t.Run("CreateWorktree passes KAIRON_REFUSE_EXISTING_BRANCH=1 across pre-check race", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX bash wrapper harness runs on Linux/macOS")
		}
		f := newHandoffFixture(t)
		ctx := context.Background()

		// Prepare an unmerged commit object in the repo without attaching it to spec/CO-009 yet.
		tmpBranchWT := filepath.Join(f.root, "race-stage")
		f.git(f.local, "worktree", "add", "--quiet", "--detach", tmpBranchWT, "main")
		unmergedSHA := f.commitFile(tmpBranchWT, "raced_create.txt", "keep\n", "raced branch commit")
		f.git(f.local, "worktree", "remove", tmpBranchWT)

		// Wrap worktree-create.sh so refs/heads/spec/CO-009 is created AFTER Go's
		// pre-check passes and right before the real worktree-create.sh runs.
		tmpScripts := t.TempDir()
		for _, name := range []string{"worktree-create.sh", "worktree-merge.sh"} {
			raw, err := os.ReadFile(filepath.Join(f.scriptsDir, name))
			if err != nil {
				t.Fatal(err)
			}
			target := name
			if name == "worktree-create.sh" {
				target = "worktree-create-real.sh"
			}
			if err := os.WriteFile(filepath.Join(tmpScripts, target), raw, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		wrapper := "#!/bin/bash\n" +
			"git update-ref refs/heads/spec/CO-009 \"" + unmergedSHA + "\"\n" +
			"exec \"" + filepath.Join(tmpScripts, "worktree-create-real.sh") + "\" \"$@\"\n"
		if err := os.WriteFile(filepath.Join(tmpScripts, "worktree-create.sh"), []byte(wrapper), 0o755); err != nil {
			t.Fatal(err)
		}

		svc, err := NewService(Config{
			RepoRoot:          f.local,
			Store:             f.store,
			ScriptsDir:        tmpScripts,
			DefaultBaseBranch: "main",
			Env:               f.env,
		})
		if err != nil {
			t.Fatal(err)
		}

		if _, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead"); !errors.Is(err, ErrWorktreeExists) {
			t.Fatalf("CreateWorktree(concurrent branch race) err = %v, want ErrWorktreeExists", err)
		}
		if got := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009"); got != unmergedSHA {
			t.Fatalf("concurrently created refs/heads/spec/CO-009 = %q, want preserved %q", got, unmergedSHA)
		}
	})

	t.Run("direct script with KAIRON_REFUSE_EXISTING_BRANCH=1 refuses existing worktree", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		wt := f.createManualWorktree("CO-009")
		advancedSHA := f.commitFile(wt, "advanced.txt", "ahead\n", "advanced commit")

		// Guarded call must refuse existing worktree with non-zero exit.
		_, stderr, err := f.svc.runScript(ctx, "worktree-create.sh", []string{
			"KAIRON_BASE_BRANCH=main",
			"KAIRON_WORKTREES_DIR=" + f.svc.worktreesDirForScript(),
			"KAIRON_REFUSE_EXISTING_BRANCH=1",
		}, "CO-009")
		if err == nil {
			t.Fatalf("worktree-create.sh(existing worktree, KAIRON_REFUSE_EXISTING_BRANCH=1) succeeded; want non-zero exit")
		}
		if !strings.Contains(stderr, "already exists") {
			t.Fatalf("stderr = %q, want message containing 'already exists'", stderr)
		}
		if got := f.git(wt, "rev-parse", "HEAD"); got != advancedSHA {
			t.Fatalf("existing worktree HEAD = %q, want preserved %q", got, advancedSHA)
		}

		// Default unguarded call preserves Kairon's existing idempotency (exit 0).
		stdout, _, err := f.svc.runScript(ctx, "worktree-create.sh", []string{
			"KAIRON_BASE_BRANCH=main",
			"KAIRON_WORKTREES_DIR=" + f.svc.worktreesDirForScript(),
		}, "CO-009")
		if err != nil {
			t.Fatalf("worktree-create.sh(default idempotent) failed: %v", err)
		}
		if strings.TrimSpace(stdout) == "" {
			t.Fatalf("worktree-create.sh(default idempotent) printed empty path")
		}
	})

	t.Run("CreateWorktree refuses racing existing worktree without duplicate event", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX bash wrapper harness runs on Linux/macOS")
		}
		f := newHandoffFixture(t)
		ctx := context.Background()

		tmpScripts := t.TempDir()
		for _, name := range []string{"worktree-create.sh", "worktree-merge.sh"} {
			raw, err := os.ReadFile(filepath.Join(f.scriptsDir, name))
			if err != nil {
				t.Fatal(err)
			}
			target := name
			if name == "worktree-create.sh" {
				target = "worktree-create-real.sh"
			}
			if err := os.WriteFile(filepath.Join(tmpScripts, target), raw, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// Simulate a second process creating the worktree + committing after
		// Go's pre-check passes and right before worktree-create.sh executes.
		wrapper := "#!/bin/bash\n" +
			"git worktree add --quiet --no-track \".worktrees/$1\" -b \"spec/$1\" main\n" +
			"printf 'raced\\n' > \".worktrees/$1/raced.txt\"\n" +
			"git -C \".worktrees/$1\" add raced.txt\n" +
			"git -C \".worktrees/$1\" commit --quiet -m 'raced commit'\n" +
			"exec \"" + filepath.Join(tmpScripts, "worktree-create-real.sh") + "\" \"$@\"\n"
		if err := os.WriteFile(filepath.Join(tmpScripts, "worktree-create.sh"), []byte(wrapper), 0o755); err != nil {
			t.Fatal(err)
		}

		svc, err := NewService(Config{
			RepoRoot:          f.local,
			Store:             f.store,
			ScriptsDir:        tmpScripts,
			DefaultBaseBranch: "main",
			Env:               f.env,
		})
		if err != nil {
			t.Fatal(err)
		}

		if _, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead"); !errors.Is(err, ErrWorktreeExists) {
			t.Fatalf("CreateWorktree(concurrent worktree race) err = %v, want ErrWorktreeExists", err)
		}
		events, err := f.store.EventsSinceSeq(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			if ev.EventType == "worktree.created" && ev.EntityID == "CO-009" {
				t.Fatalf("unexpected duplicate worktree.created event recorded on racing existing worktree: %+v", ev)
			}
		}
	})
}

func TestCleanupWorktrees_DeadOwnerPreservedUntilLeaseExpiryOrTerminalHandoff(t *testing.T) {
	t.Run("dead owner preserved before lease expiry then reaped after expiry", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
		alive := false
		f.svc.now = func() time.Time { return now }
		f.svc.isProcessAlive = func(int) bool { return alive }

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		f.commitFile(wt.Path, "short_lived_caller.txt", "ok\n", "commit")
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/307",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		qaWT, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
		if err != nil {
			t.Fatalf("PrepareQAWorktree: %v", err)
		}

		// Owner PID has exited (short-lived CLI caller), but lease has 25 minutes left
		// and handoff is still active: QA worktree MUST be preserved.
		now = now.Add(5 * time.Minute)
		if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
			t.Fatalf("CleanupWorktrees(dead owner before TTL): %v", err)
		}
		if _, err := os.Stat(qaWT.Path); err != nil {
			t.Fatalf("QA worktree %q deleted before lease expiry when owner PID exited: %v", qaWT.Path, err)
		}

		// Once lease expires with dead owner, CleanupWorktrees reaps the leftover QA worktree.
		now = now.Add(30 * time.Minute)
		if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
			t.Fatalf("CleanupWorktrees(dead owner after TTL): %v", err)
		}
		if _, err := os.Stat(qaWT.Path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expired QA worktree %q still exists after lease expiry: %v", qaWT.Path, err)
		}
	})

	t.Run("dead owner reaped immediately when handoff is terminal", func(t *testing.T) {
		f := newHandoffFixture(t)
		ctx := context.Background()

		now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
		f.svc.now = func() time.Time { return now }
		f.svc.isProcessAlive = func(int) bool { return false }

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		f.commitFile(wt.Path, "terminal_handoff.txt", "ok\n", "commit")
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/308",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		qaWT, err := f.svc.PrepareQAWorktree(ctx, sub.Handoff.ID)
		if err != nil {
			t.Fatalf("PrepareQAWorktree: %v", err)
		}

		// Transition handoff to terminal merged status while lease is still unexpired.
		if _, err := f.store.UpdateHandoffStatus(ctx, sub.Handoff.ID, "merged", "merge-service"); err != nil {
			t.Fatal(err)
		}
		now = now.Add(5 * time.Minute)
		if _, err := f.svc.CleanupWorktrees(ctx); err != nil {
			t.Fatalf("CleanupWorktrees(dead owner + terminal handoff): %v", err)
		}
		if _, err := os.Stat(qaWT.Path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("QA worktree %q still exists after owner died and handoff became merged: %v", qaWT.Path, err)
		}
	})
}

func TestMergeIfApproved_RenewsMergeClaimPastTTLAndGuardsLiveOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX bash merge wrapper harness runs on Linux/macOS")
	}

	f := newHandoffFixture(t)
	ctx := context.Background()

	// Wrap worktree-merge.sh so the Git merge phase intentionally outlives
	// MergeClaimTTL (90ms TTL vs 350ms merge duration).
	tmpScripts := t.TempDir()
	for _, name := range []string{"worktree-create.sh", "worktree-merge.sh"} {
		raw, err := os.ReadFile(filepath.Join(f.scriptsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		target := name
		if name == "worktree-merge.sh" {
			target = "worktree-merge-real.sh"
		}
		if err := os.WriteFile(filepath.Join(tmpScripts, target), raw, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	startedFile := filepath.Join(tmpScripts, "merge-started")
	wrapper := "#!/bin/bash\n" +
		"touch \"" + startedFile + "\"\n" +
		"sleep 0.35\n" +
		"exec \"" + filepath.Join(tmpScripts, "worktree-merge-real.sh") + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(tmpScripts, "worktree-merge.sh"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        tmpScripts,
		DefaultBaseBranch: "main",
		Env:               f.env,
		MergeClaimTTL:     90 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	wt, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	sha := f.commitFile(wt.Path, "renew_claim.txt", "ok\n", "commit for long merge")
	sub, err := svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/401",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-pass-renew",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        sha,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict PASS: %v", err)
	}

	st2, err := store.Open(ctx, f.store.Path())
	if err != nil {
		t.Fatalf("open second store handle: %v", err)
	}
	t.Cleanup(func() { _ = st2.Close() })

	svc2, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             st2,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
		MergeClaimTTL:     90 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService(svc2): %v", err)
	}

	type probeResult struct {
		failErr  error
		stealErr error
	}
	probeCh := make(chan probeResult, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, statErr := os.Stat(startedFile); statErr == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		// Wait well past the initial 90ms MergeClaimTTL while worktree-merge.sh is still running.
		time.Sleep(160 * time.Millisecond)

		var pr probeResult
		_, pr.failErr = st2.RecordQAVerdict(ctx, store.QAVerdict{
			ID:             "v-fail-past-ttl",
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        sha,
			Verdict:        "FAIL",
			ReviewerSeatID: "qa-verifier",
			Summary:        "late veto after initial TTL",
		}, "qa-verifier")
		_, pr.stealErr = svc2.MergeIfApproved(ctx, "CO-009")
		probeCh <- pr
	}()

	res, mergeErr := svc.MergeIfApproved(ctx, "CO-009")
	pr := <-probeCh

	if mergeErr != nil {
		t.Fatalf("MergeIfApproved past initial TTL failed: %v", mergeErr)
	}
	if res.HeadSHA != sha {
		t.Fatalf("res.HeadSHA = %q, want %q", res.HeadSHA, sha)
	}
	if !errors.Is(pr.failErr, store.ErrConflict) {
		t.Fatalf("RecordQAVerdict(FAIL) past initial TTL err = %v, want store.ErrConflict", pr.failErr)
	}
	if !errors.Is(pr.stealErr, ErrHandoffLocked) {
		t.Fatalf("competing MergeIfApproved past initial TTL err = %v, want ErrHandoffLocked", pr.stealErr)
	}
	row, err := f.store.GetHandoff(ctx, sub.Handoff.ID)
	if err != nil || row.Status != "merged" {
		t.Fatalf("handoff status = %q (err=%v), want merged", row.Status, err)
	}

	// Part 2: Expired merge claim with live owner PID cannot be stolen by MergeIfApproved,
	// whereas a dead owner PID reclaims cleanly.
	f.seedTicket("CO-010", "main")
	wt010, err := f.svc.CreateWorktree(ctx, "CO-010", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-010): %v", err)
	}
	sha010 := f.commitFile(wt010.Path, "live_pid_claim.txt", "ok\n", "commit")
	sub010, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-010",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt010.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/403",
	})
	if err != nil {
		t.Fatalf("Submit(CO-010): %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID: "v-pass-010", HandoffID: sub010.Handoff.ID, TicketID: "CO-010",
		HeadSHA: sha010, Verdict: "PASS", ReviewerSeatID: "qa-verifier", Summary: "pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict(CO-010): %v", err)
	}

	// Seed a short-lived claim held by PID 88888 and let its TTL expire while
	// remaining inside the bounded live-owner grace window (TTL..2*TTL).
	if _, err := f.store.ClaimHandoffMerge(ctx, "CO-010", "claim-other-proc", 88888, 250*time.Millisecond, nil, func(store.MergeSnapshot) (store.MergeClaimDecision, error) {
		return store.MergeClaimDecision{HandoffID: sub010.Handoff.ID, Actor: "merge-service"}, nil
	}); err != nil {
		t.Fatalf("seed claim-other-proc: %v", err)
	}
	time.Sleep(290 * time.Millisecond)

	ownerAlive := true
	svcLiveGuard, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
		IsProcessAlive:    func(pid int) bool { return pid == 88888 && ownerAlive },
	})
	if err != nil {
		t.Fatalf("NewService(svcLiveGuard): %v", err)
	}
	if _, err := svcLiveGuard.MergeIfApproved(ctx, "CO-010"); !errors.Is(err, ErrHandoffLocked) {
		t.Fatalf("MergeIfApproved(expired claim with live owner PID) err = %v, want ErrHandoffLocked", err)
	}

	ownerAlive = false
	if _, err := svcLiveGuard.MergeIfApproved(ctx, "CO-010"); err != nil {
		t.Fatalf("MergeIfApproved(expired claim after owner PID died) failed: %v", err)
	}

	// Part 3: If claim is lost BEFORE worktree-merge.sh runs, MergeIfApproved aborts
	// before invoking worktree-merge.sh so refs/heads/main is never mutated.
	f.seedTicket("CO-011", "main")
	wt011, err := f.svc.CreateWorktree(ctx, "CO-011", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree(CO-011): %v", err)
	}
	sha011 := f.commitFile(wt011.Path, "abort_before_merge.txt", "ok\n", "commit")
	sub011, err := f.svc.Submit(ctx, SubmitRequest{
		TicketID:            "CO-011",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt011.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/404",
	})
	if err != nil {
		t.Fatalf("Submit(CO-011): %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID: "v-pass-011", HandoffID: sub011.Handoff.ID, TicketID: "CO-011",
		HeadSHA: sha011, Verdict: "PASS", ReviewerSeatID: "qa-verifier", Summary: "pass",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict(CO-011): %v", err)
	}

	mergeRanMarker := filepath.Join(t.TempDir(), "merge-ran")
	abortScripts := t.TempDir()
	rawCreate, err := os.ReadFile(filepath.Join(f.scriptsDir, "worktree-create.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(abortScripts, "worktree-create.sh"), rawCreate, 0o755); err != nil {
		t.Fatal(err)
	}
	abortMergeScript := "#!/bin/bash\ntouch \"" + mergeRanMarker + "\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(abortScripts, "worktree-merge.sh"), []byte(abortMergeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	// Open a separate DB connection and intercept `git status --porcelain` (which runs
	// right before worktree-merge.sh) to force claim loss by deleting the claim row.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath git: %v", err)
	}
	shimDir := t.TempDir()
	statusHit := filepath.Join(shimDir, "status-hit")
	statusGo := filepath.Join(shimDir, "status-go")
	shimScript := "#!/bin/bash\n" +
		"REAL_GIT=\"" + realGit + "\"\n" +
		"if [ \"$1\" = \"status\" ] && [ \"$2\" = \"--porcelain\" ] && [ ! -f \"" + statusHit + "\" ]; then\n" +
		"  touch \"" + statusHit + "\"\n" +
		"  for i in $(seq 1 200); do\n" +
		"    [ -f \"" + statusGo + "\" ] && break\n" +
		"    sleep 0.01\n" +
		"  done\n" +
		"fi\n" +
		"exec \"$REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shimScript), 0o755); err != nil {
		t.Fatal(err)
	}
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+origPath)

	// Close a dedicated store handle right before worktree-merge.sh executes so
	// pre-merge claim renewal fails and aborts before Git merges onto main.
	stAbort, err := store.Open(ctx, f.store.Path())
	if err != nil {
		t.Fatalf("open stAbort: %v", err)
	}
	t.Cleanup(func() { _ = stAbort.Close() })

	svcAbort, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             stAbort,
		ScriptsDir:        abortScripts,
		DefaultBaseBranch: "main",
		Env:               f.env,
		MergeClaimTTL:     60 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService(svcAbort): %v", err)
	}
	mainBefore := f.git(f.local, "rev-parse", "refs/heads/main")
	abortDone := make(chan struct{})
	go func() {
		defer close(abortDone)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, statErr := os.Stat(statusHit); statErr == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = stAbort.Close()
		_ = os.WriteFile(statusGo, []byte("go\n"), 0o644)
	}()

	_, abortErr := svcAbort.MergeIfApproved(ctx, "CO-011")
	<-abortDone
	t.Setenv("PATH", origPath)
	if abortErr == nil {
		t.Fatalf("svcAbort.MergeIfApproved unexpectedly succeeded when claim renewal failed")
	}
	if _, statErr := os.Stat(mergeRanMarker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("worktree-merge.sh ran despite pre-merge claim renewal failure (statErr=%v)", statErr)
	}
	if mainAfter := f.git(f.local, "rev-parse", "refs/heads/main"); mainAfter != mainBefore {
		t.Fatalf("refs/heads/main mutated despite aborted merge: before=%s after=%s", mainBefore, mainAfter)
	}
}

func TestMergeIfApproved_DefersRetirementUntilAfterFinalize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX bash git-shim harness runs on Linux/macOS")
	}

	runCase := func(t *testing.T, mode string) {
		t.Helper()
		f := newHandoffFixture(t)
		ctx := context.Background()

		wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
		if err != nil {
			t.Fatalf("CreateWorktree: %v", err)
		}
		approvedSHA := f.commitFile(wt.Path, mode+"_defer.txt", "ok\n", "commit")
		sub, err := f.svc.Submit(ctx, SubmitRequest{
			TicketID:            "CO-009",
			SeatID:              "backend-lead",
			BaseGitSHA:          wt.BaseGitSHA,
			SpecVersion:         "v1",
			QACheckCmd:          "go test ./...",
			StagedArtifactOrURL: "https://example.invalid/pr/402",
		})
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
			ID:             "v-pass-defer-" + mode,
			HandoffID:      sub.Handoff.ID,
			TicketID:       "CO-009",
			HeadSHA:        approvedSHA,
			Verdict:        "PASS",
			ReviewerSeatID: "qa-verifier",
			Summary:        "pass",
		}, "qa-verifier"); err != nil {
			t.Fatalf("RecordQAVerdict: %v", err)
		}

		// Integrate approvedSHA onto main while leaving builder worktree + spec/CO-009 intact.
		if mode == "already_integrated" {
			f.git(f.local, "merge", "--ff-only", approvedSHA)
		} else {
			f.git(f.local, "merge", "--no-ff", approvedSHA, "-m", "Merge spec/CO-009 ("+approvedSHA+")")
		}

		// Open a dedicated store handle st1 that we will close mid-operation so
		// FinalizeHandoffMerge fails deterministically.
		st1, err := store.Open(ctx, f.store.Path())
		if err != nil {
			t.Fatalf("open st1: %v", err)
		}
		t.Cleanup(func() { _ = st1.Close() })

		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatalf("LookPath git: %v", err)
		}
		shimDir := t.TempDir()
		hitMarker := filepath.Join(shimDir, "hit.marker")
		goMarker := filepath.Join(shimDir, "go.marker")
		var matchExpr string
		if mode == "already_integrated" {
			matchExpr = `[ "$1" = "merge-base" ] && [ "$2" = "--is-ancestor" ]`
		} else {
			matchExpr = `[ "$1" = "rev-list" ] && [ "$2" = "--merges" ]`
		}
		shimScript := "#!/bin/bash\n" +
			"REAL_GIT=\"" + realGit + "\"\n" +
			"if " + matchExpr + " && [ ! -f \"" + hitMarker + "\" ]; then\n" +
			"  touch \"" + hitMarker + "\"\n" +
			"  for i in $(seq 1 200); do\n" +
			"    [ -f \"" + goMarker + "\" ] && break\n" +
			"    sleep 0.01\n" +
			"  done\n" +
			"fi\n" +
			"exec \"$REAL_GIT\" \"$@\"\n"
		if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shimScript), 0o755); err != nil {
			t.Fatal(err)
		}

		shimEnv := make([]string, 0, len(f.env)+1)
		pathUpdated := false
		for _, kv := range f.env {
			if strings.HasPrefix(kv, "PATH=") {
				shimEnv = append(shimEnv, "PATH="+shimDir+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
				pathUpdated = true
			} else {
				shimEnv = append(shimEnv, kv)
			}
		}
		if !pathUpdated {
			shimEnv = append(shimEnv, "PATH="+shimDir)
		}

		origPath := os.Getenv("PATH")
		t.Setenv("PATH", shimDir+string(os.PathListSeparator)+origPath)

		svc1, err := NewService(Config{
			RepoRoot:          f.local,
			Store:             st1,
			ScriptsDir:        f.scriptsDir,
			DefaultBaseBranch: "main",
			Env:               shimEnv,
			MergeClaimTTL:     60 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewService(svc1): %v", err)
		}

		doneCh := make(chan struct{})
		go func() {
			defer close(doneCh)
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, statErr := os.Stat(hitMarker); statErr == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			_ = st1.Close()
			_ = os.WriteFile(goMarker, []byte("go\n"), 0o644)
		}()

		_, err = svc1.MergeIfApproved(ctx, "CO-009")
		<-doneCh
		t.Setenv("PATH", origPath)
		if err == nil {
			t.Fatalf("svc1.MergeIfApproved(%s) unexpectedly succeeded with closed store", mode)
		}

		// Handoff status must still be "submitted" and builder worktree + branch MUST survive!
		row, getErr := f.store.GetHandoff(ctx, sub.Handoff.ID)
		if getErr != nil || row.Status != "submitted" {
			t.Fatalf("handoff status after failed finalize = %q (err=%v), want submitted", row.Status, getErr)
		}
		if _, statErr := os.Stat(wt.Path); statErr != nil {
			t.Fatalf("builder worktree %q deleted before FinalizeHandoffMerge succeeded (%s): %v", wt.Path, mode, statErr)
		}
		if branchTip := f.git(f.local, "rev-parse", "refs/heads/spec/CO-009"); branchTip != approvedSHA {
			t.Fatalf("refs/heads/spec/CO-009 = %q after failed finalize (%s), want preserved %q", branchTip, mode, approvedSHA)
		}

		// After the crashed process's short claim expires (dead owner), retry succeeds,
		// marks the handoff merged, and THEN retires the clean worktree and branch.
		time.Sleep(90 * time.Millisecond)
		svc2, err := NewService(Config{
			RepoRoot:          f.local,
			Store:             f.store,
			ScriptsDir:        f.scriptsDir,
			DefaultBaseBranch: "main",
			Env:               f.env,
			IsProcessAlive:    func(int) bool { return false },
		})
		if err != nil {
			t.Fatalf("NewService(svc2): %v", err)
		}
		if _, err := svc2.MergeIfApproved(ctx, "CO-009"); err != nil {
			t.Fatalf("svc2.MergeIfApproved(%s) retry failed: %v", mode, err)
		}
		row, getErr = f.store.GetHandoff(ctx, sub.Handoff.ID)
		if getErr != nil || row.Status != "merged" {
			t.Fatalf("handoff status after successful finalize = %q (err=%v), want merged", row.Status, getErr)
		}
		if _, statErr := os.Stat(wt.Path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("clean builder worktree %q not retired after FinalizeHandoffMerge succeeded (%s): statErr=%v", wt.Path, mode, statErr)
		}
		if _, _, revErr := f.run(f.local, "git", "rev-parse", "--verify", "--quiet", "refs/heads/spec/CO-009^{commit}"); revErr == nil {
			t.Fatalf("refs/heads/spec/CO-009 not deleted after FinalizeHandoffMerge succeeded (%s)", mode)
		}
	}

	t.Run("already integrated path", func(t *testing.T) { runCase(t, "already_integrated") })
	t.Run("crash recovery path", func(t *testing.T) { runCase(t, "crash_recovery") })
}

func TestMergeClaimRenewRetryBackoff(t *testing.T) {
	if got := mergeClaimRenewRetryBackoff(20 * time.Millisecond); got != 5*time.Millisecond {
		t.Fatalf("mergeClaimRenewRetryBackoff(20ms) = %v, want 5ms", got)
	}
	if got := mergeClaimRenewRetryBackoff(4 * time.Millisecond); got != 2*time.Millisecond {
		t.Fatalf("mergeClaimRenewRetryBackoff(4ms) = %v, want 2ms", got)
	}
	if got := mergeClaimRenewRetryBackoff(1 * time.Millisecond); got != 1*time.Millisecond {
		t.Fatalf("mergeClaimRenewRetryBackoff(1ms) = %v, want 1ms", got)
	}
	if got := mergeClaimRenewRetryBackoff(10 * time.Second); got != 100*time.Millisecond {
		t.Fatalf("mergeClaimRenewRetryBackoff(10s) = %v, want capped 100ms", got)
	}
}

func TestMergeIfApproved_PostFinalizeRetireErrorReturnsMergeResult(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX bash git-shim harness runs on Linux/macOS")
	}
	ctx := context.Background()
	f := newHandoffFixture(t)

	wt, err := f.svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	headSHA := f.commitFile(wt.Path, "retire_err.txt", "content\n", "commit retire err test")
	sub, err := f.svc.Submit(ctx, SubmitRequest{
		HandoffID:           "h-retire-err",
		TicketID:            "CO-009",
		SeatID:              "backend-lead",
		BaseGitSHA:          wt.BaseGitSHA,
		SpecVersion:         "v1",
		QACheckCmd:          "go test ./...",
		StagedArtifactOrURL: "https://example.invalid/pr/403",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := f.store.RecordQAVerdict(ctx, store.QAVerdict{
		ID:             "v-retire-err",
		HandoffID:      sub.Handoff.ID,
		TicketID:       "CO-009",
		HeadSHA:        headSHA,
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "approved",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// Pre-integrate the approved commit on main so MergeIfApproved takes the
	// already-integrated finalize + deferred-retire path, and inject a
	// failing git shim during retireMergedBranchAndWorktree.
	f.git(f.local, "merge", "--no-ff", "-m", "pre-integrate", headSHA)

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git): %v", err)
	}
	shimDir := t.TempDir()
	realGit = filepath.ToSlash(realGit)
	shimScript := "#!/bin/bash\n" +
		"if [ \"$1\" = \"worktree\" ] && [ \"$2\" = \"list\" ]; then\n" +
		"  echo \"simulated retire failure\" >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"exec \"" + realGit + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shimScript), 0o755); err != nil {
		t.Fatal(err)
	}

	shimEnv := make([]string, 0, len(f.env)+1)
	pathUpdated := false
	for _, kv := range f.env {
		if strings.HasPrefix(kv, "PATH=") {
			shimEnv = append(shimEnv, "PATH="+shimDir+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
			pathUpdated = true
		} else {
			shimEnv = append(shimEnv, kv)
		}
	}
	if !pathUpdated {
		shimEnv = append(shimEnv, "PATH="+shimDir)
	}

	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               shimEnv,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	res, err := svc.MergeIfApproved(ctx, "CO-009")
	if err == nil {
		t.Fatalf("MergeIfApproved unexpectedly succeeded despite retire failure")
	}
	if res.TicketID != "CO-009" || res.HandoffID != sub.Handoff.ID || res.HeadSHA != headSHA || res.MergeCommitSHA == "" || res.ApprovalSource != "qa_pass" || res.VerdictID != "v-retire-err" || res.Event.Seq == 0 {
		t.Fatalf("MergeIfApproved returned incomplete MergeResult alongside retireErr (%v): %+v", err, res)
	}
	row, getErr := f.store.GetHandoff(ctx, sub.Handoff.ID)
	if getErr != nil || row.Status != "merged" {
		t.Fatalf("handoff status = %q (err=%v), want merged", row.Status, getErr)
	}
}

func TestWorktreeMergeScript_PorcelainZCustomWorktreePath(t *testing.T) {
	// Verify repo script and template script remain byte-identical.
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	repoScriptBytes, err := os.ReadFile(filepath.Join(repoRoot, ".kairon", "scripts", "worktree-merge.sh"))
	if err != nil {
		t.Fatalf("read .kairon/scripts/worktree-merge.sh: %v", err)
	}
	tmplScriptBytes, err := os.ReadFile(filepath.Join(repoRoot, "cmd", "kairon", "templates", "kairon", "scripts", "worktree-merge.sh"))
	if err != nil {
		t.Fatalf("read template worktree-merge.sh: %v", err)
	}
	if !bytes.Equal(repoScriptBytes, tmplScriptBytes) {
		t.Fatalf(".kairon/scripts/worktree-merge.sh and cmd/kairon/templates/kairon/scripts/worktree-merge.sh differ")
	}

	runCase := func(t *testing.T, mode string) {
		t.Helper()
		f := newHandoffFixture(t)
		customWT := filepath.Join(t.TempDir(), "custom-checkout-"+mode)
		f.git(f.local, "worktree", "add", "-b", "spec/CO-009", customWT, "main")
		expectedSHA := f.commitFile(customWT, "custom.txt", "ok\n", "custom path commit")

		switch mode {
		case "dirty":
			if err := os.WriteFile(filepath.Join(customWT, "uncommitted.txt"), []byte("wip\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		case "locked":
			f.git(f.local, "worktree", "lock", "--reason", "test lock", customWT)
		}

		scriptPath := filepath.Join(repoRoot, ".kairon", "scripts", "worktree-merge.sh")
		bashPath := resolveBashForTest(t)
		cmd := exec.Command(bashPath, scriptPath, "CO-009")
		cmd.Dir = f.local
		cmd.Env = f.env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("worktree-merge.sh(%s) failed: %v\n%s", mode, err, string(out))
		}

		// Branch MUST be preserved because the custom-path worktree is dirty/locked.
		if tip := f.git(f.local, "rev-parse", "--verify", "refs/heads/spec/CO-009"); tip != expectedSHA {
			t.Fatalf("refs/heads/spec/CO-009 = %q after %s custom-path merge, want preserved %q", tip, mode, expectedSHA)
		}
		if _, statErr := os.Stat(customWT); statErr != nil {
			t.Fatalf("custom worktree %q missing after %s merge: %v", customWT, mode, statErr)
		}
	}

	t.Run("dirty custom worktree preserves branch", func(t *testing.T) { runCase(t, "dirty") })
	t.Run("locked custom worktree preserves branch", func(t *testing.T) { runCase(t, "locked") })
}

func resolveBashForTest(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	t.Skip("bash not available on PATH")
	return ""
}

func TestAcquireRepoMergeLock_SerializesAcrossServicesAndRespectsCancel(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	svc2, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        f.scriptsDir,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService(svc2): %v", err)
	}

	unlock1, err := f.svc.acquireRepoMergeLock(ctx)
	if err != nil {
		t.Fatalf("svc1.acquireRepoMergeLock: %v", err)
	}

	// Second Service sharing the same repo must block until cancelled or unlocked.
	waitCtx, waitCancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer waitCancel()
	if _, err := svc2.acquireRepoMergeLock(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		unlock1()
		t.Fatalf("svc2.acquireRepoMergeLock while held err = %v, want DeadlineExceeded", err)
	}

	// Once released, svc2 acquires cleanly.
	unlock1()
	unlock2, err := svc2.acquireRepoMergeLock(ctx)
	if err != nil {
		t.Fatalf("svc2.acquireRepoMergeLock after release: %v", err)
	}
	unlock2()
}

func TestCreateWorktree_UsesNativeTargetPathIgnoringStdout(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()

	wrapScripts := t.TempDir()
	realCreate := filepath.ToSlash(filepath.Join(f.scriptsDir, "worktree-create.sh"))
	// Simulate Git Bash on Windows printing a POSIX path (/c/...) instead of a native path.
	wrapper := "#!/bin/bash\nbash \"" + realCreate + "\" \"$@\" >/dev/null\necho \"/c/nonexistent/posix/worktree/$1\"\n"
	if err := os.WriteFile(filepath.Join(wrapScripts, "worktree-create.sh"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	rawMerge, err := os.ReadFile(filepath.Join(f.scriptsDir, "worktree-merge.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrapScripts, "worktree-merge.sh"), rawMerge, 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		RepoRoot:          f.local,
		Store:             f.store,
		ScriptsDir:        wrapScripts,
		DefaultBaseBranch: "main",
		Env:               f.env,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	wt, err := svc.CreateWorktree(ctx, "CO-009", "main", "backend-lead")
	if err != nil {
		t.Fatalf("CreateWorktree with POSIX stdout failed: %v", err)
	}
	wantPath := filepath.Join(f.local, ".worktrees", "CO-009")
	if wt.Path != wantPath {
		t.Fatalf("wt.Path = %q, want native %q", wt.Path, wantPath)
	}
}

func TestWorktreeCreateScript_CanonicalizesDotSlashDir(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	repoBytes, err := os.ReadFile(filepath.Join(repoRoot, ".kairon", "scripts", "worktree-create.sh"))
	if err != nil {
		t.Fatal(err)
	}
	tmplBytes, err := os.ReadFile(filepath.Join(repoRoot, "cmd", "kairon", "templates", "kairon", "scripts", "worktree-create.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(repoBytes, tmplBytes) {
		t.Fatalf(".kairon/scripts/worktree-create.sh and cmd/kairon/templates/kairon/scripts/worktree-create.sh differ")
	}

	f := newHandoffFixture(t)
	scriptPath := filepath.Join(repoRoot, ".kairon", "scripts", "worktree-create.sh")
	bashPath := resolveBashForTest(t)
	env := append(append([]string{}, f.env...), "KAIRON_WORKTREES_DIR=./trees")

	for run := 1; run <= 2; run++ {
		cmd := exec.Command(bashPath, scriptPath, "CO-009")
		cmd.Dir = f.local
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("worktree-create.sh run %d failed: %v\n%s", run, err, string(out))
		}
	}
}

func TestWorktreeMergeScript_UnpinnedNoOpPreservesConcurrentCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX bash git-shim harness runs on Linux/macOS")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	f := newHandoffFixture(t)

	wtPath := filepath.Join(f.local, ".worktrees", "CO-009")
	f.git(f.local, "worktree", "add", "-b", "spec/CO-009", wtPath, "main")
	// Keep spec/CO-009 at main's commit so `git merge` is a no-op with no HEAD^2.

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	injectedMarker := filepath.Join(shimDir, "injected")
	shimScript := "#!/bin/bash\n" +
		"REAL_GIT=\"" + realGit + "\"\n" +
		"\"$REAL_GIT\" \"$@\"\n" +
		"RC=$?\n" +
		"if [ \"$1\" = \"merge\" ] && [ $RC -eq 0 ] && [ ! -f \"" + injectedMarker + "\" ]; then\n" +
		"  touch \"" + injectedMarker + "\"\n" +
		"  echo \"concurrent\" > \"" + wtPath + "/concurrent.txt\"\n" +
		"  \"$REAL_GIT\" -C \"" + wtPath + "\" add concurrent.txt\n" +
		"  \"$REAL_GIT\" -C \"" + wtPath + "\" commit --quiet -m \"concurrent builder commit\"\n" +
		"fi\n" +
		"exit $RC\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shimScript), 0o755); err != nil {
		t.Fatal(err)
	}

	scriptPath := filepath.Join(repoRoot, ".kairon", "scripts", "worktree-merge.sh")
	bashPath := resolveBashForTest(t)
	env := make([]string, 0, len(f.env)+1)
	for _, kv := range f.env {
		if strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
			env = append(env, "PATH="+shimDir+string(os.PathListSeparator)+strings.TrimPrefix(kv, kv[:5]))
		} else {
			env = append(env, kv)
		}
	}
	cmd := exec.Command(bashPath, scriptPath, "CO-009")
	cmd.Dir = f.local
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("worktree-merge.sh failed: %v\n%s", err, string(out))
	}

	// Branch MUST still exist because the concurrent commit landed after the no-op merge.
	if _, _, revErr := f.svc.runGit(context.Background(), f.local, nil, "rev-parse", "--verify", "refs/heads/spec/CO-009"); revErr != nil {
		t.Fatalf("spec/CO-009 was deleted after concurrent commit during unpinned no-op merge: %v\n%s", revErr, string(out))
	}
}

func TestRunScript_KillsProcessGroupOnCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process group test runs on Linux/macOS")
	}
	f := newHandoffFixture(t)
	scriptsDir := t.TempDir()
	hangScript := "#!/bin/bash\nsleep 30 &\nwait\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "hang.sh"), []byte(hangScript), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, req := range []string{"worktree-create.sh", "worktree-merge.sh"} {
		raw, err := os.ReadFile(filepath.Join(f.scriptsDir, req))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scriptsDir, req), raw, 0o755); err != nil {
			t.Fatal(err)
		}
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

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, runErr := svc.runScript(ctx, "hang.sh", nil)
	elapsed := time.Since(start)
	if !errors.Is(runErr, context.DeadlineExceeded) {
		t.Fatalf("runScript(hang.sh) err = %v, want DeadlineExceeded", runErr)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("runScript(hang.sh) took %v to cancel, expected prompt process-group kill", elapsed)
	}
}
