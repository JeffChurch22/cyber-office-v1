package territory

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jbrinkman/kairon/internal/acp"
	"github.com/jbrinkman/kairon/internal/store"
)

type stubScopedGrantChecker struct {
	grantErr error
	pathErr  error
}

func (g stubScopedGrantChecker) CheckGrant(_ context.Context, _, _ string) error {
	return g.grantErr
}

func (g stubScopedGrantChecker) CheckGrantPath(_ context.Context, _, _, _ string) error {
	if g.grantErr != nil {
		return g.grantErr
	}
	return g.pathErr
}

func TestContractorNoActiveTicketCannotReadOrWriteProjectFiles(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()

	idle := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
	})

	targets := []string{
		filepath.Join(ws, "src", "main.go"),
		filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory", "x"),
		filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "a.png"),
		filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md"),
		filepath.Join(ws, ".office", "desks", "audio-contractor", "notes.md"),
		filepath.Join(ws, ".office", "handoff", "CO-010", "handoff.yaml"),
		filepath.Join(ws, ".office", "archives", "tickets", "CO-010", "snapshot.zip"),
		filepath.Join(ws, ".office", "office.db"),
	}
	for _, p := range targets {
		assertDenied(t, idle.AuthorizePath(ctx, acp.FileOpRead, p), false, "idle contractor read "+p)
		assertDenied(t, idle.AuthorizePath(ctx, acp.FileOpWrite, p), false, "idle contractor write "+p)
	}
}

func TestContractorFailClosedWithoutGrantCheckerAndScopedGrantEnforcement(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()

	asset := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "a.png")
	handoff := filepath.Join(ws, ".office", "handoff", "CO-010", "handoff.yaml")

	// Contractor with ActiveTickets but nil GrantChecker must fail closed.
	noChecker := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ActiveTickets: []string{"CO-010"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
	})
	assertDenied(t, noChecker.AuthorizePath(ctx, acp.FileOpRead, asset), false, "nil grant checker read worktree")
	assertDenied(t, noChecker.AuthorizePath(ctx, acp.FileOpWrite, asset), false, "nil grant checker write worktree")
	assertDenied(t, noChecker.AuthorizePath(ctx, acp.FileOpRead, handoff), false, "nil grant checker read handoff")
	assertDenied(t, noChecker.AuthorizePath(ctx, acp.FileOpWrite, handoff), false, "nil grant checker write handoff")

	// ScopedGrantChecker errors must propagate via errors.Is through PathAuthorizer.
	sentinelRevoked := errors.New("revoked sentinel")
	revokedAuth := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ActiveTickets: []string{"CO-010"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
		GrantChecker:  stubScopedGrantChecker{grantErr: sentinelRevoked},
	})
	err := revokedAuth.AuthorizePath(ctx, acp.FileOpRead, asset)
	assertDenied(t, err, false, "revoked scoped checker read worktree")
	if !errors.Is(err, sentinelRevoked) {
		t.Fatalf("expected wrapped sentinelRevoked, got %v", err)
	}

	// ScopedGrantChecker path check enforces grant scope even when Policy globs are "**".
	sentinelScope := errors.New("scope sentinel")
	outOfScopeAuth := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ActiveTickets: []string{"CO-010"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
		GrantChecker:  stubScopedGrantChecker{pathErr: sentinelScope},
	})
	err = outOfScopeAuth.AuthorizePath(ctx, acp.FileOpWrite, asset)
	assertDenied(t, err, false, "scoped checker out-of-scope write")
	if !errors.Is(err, sentinelScope) {
		t.Fatalf("expected wrapped sentinelScope, got %v", err)
	}
}

func setupContractorFixture(t *testing.T, bossCap float64, nowFn func() time.Time) (string, *store.Store, *ContractorManager) {
	t.Helper()
	ctx := context.Background()
	base := t.TempDir()
	ws := filepath.Join(base, "workspace")
	if err := os.MkdirAll(filepath.Join(ws, ".office", "desks", "backend-lead"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md"), []byte("lead notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(ctx, filepath.Join(ws, ".office", "office.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	seats := []store.Seat{
		{ID: "ceo", Role: "ceo", Department: "Executive", Kind: "permanent", Status: "working"},
		{ID: "boss", Role: "boss", Department: "Executive", Kind: "permanent", Status: "working"},
		{ID: "backend-lead", Role: "lead", Department: "Backend", Kind: "permanent", Status: "working"},
		{
			ID:             "audio-contractor",
			Role:           "audio-specialist",
			Department:     "Media",
			Kind:           "contractor",
			Model:          "gemini-4-hydrogen-medium",
			Status:         "idle",
			ConversationID: "conv-audio-specialist-1",
		},
	}
	for _, s := range seats {
		if _, err := st.UpsertSeat(ctx, s, "ceo"); err != nil {
			t.Fatalf("UpsertSeat(%s): %v", s.ID, err)
		}
	}
	for _, tid := range []string{"CO-010", "CO-011", "CO-012"} {
		if _, err := st.CreateTicket(ctx, store.Ticket{ID: tid, Title: "Ticket " + tid}, "boss"); err != nil {
			t.Fatalf("CreateTicket(%s): %v", tid, err)
		}
	}

	mgr, err := NewContractorManager(ContractorConfig{
		WorkspaceRoot:    ws,
		Store:            st,
		BossBudgetCapUSD: bossCap,
		GrantTTL:         2 * time.Hour,
		Now:              nowFn,
	})
	if err != nil {
		t.Fatalf("NewContractorManager: %v", err)
	}
	return ws, st, mgr
}

func TestContractorEngage_WithinBossCap_CreatesWorktreeAndScopedToken(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ws, st, mgr := setupContractorFixture(t, 50.0, func() time.Time { return now })

	// Before hire: idle contractor cannot read or write anything.
	idleAuth, err := mgr.IdleAuthorizer("audio-contractor")
	if err != nil {
		t.Fatalf("IdleAuthorizer: %v", err)
	}
	assertDenied(t, idleAuth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, "src", "main.go")), false, "pre-hire read src")
	assertDenied(t, idleAuth.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "sfx.wav")), false, "pre-hire write worktree")

	res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 40.0, "boss")
	if err != nil {
		t.Fatalf("Engage within Boss cap: %v", err)
	}
	if res.Status != store.ContractorGrantActive || res.Token == "" || res.Grant.ID == "" {
		t.Fatalf("unexpected Engage result: %+v", res)
	}

	// .worktrees/contractor-CO-010/ exists on disk.
	wtPath := filepath.Join(ws, ".worktrees", "contractor-CO-010")
	info, err := os.Stat(wtPath)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected worktree dir %s to exist: info=%v err=%v", wtPath, info, err)
	}

	// AuthorizerForToken grants access inside assets/** and handoff tray, denies everything else.
	auth, err := mgr.AuthorizerForToken(ctx, res.Token, "**/.env*")
	if err != nil {
		t.Fatalf("AuthorizerForToken: %v", err)
	}
	allowedAsset := filepath.Join(wtPath, "assets", "sfx.wav")
	if err := auth.AuthorizePath(ctx, acp.FileOpWrite, allowedAsset); err != nil {
		t.Fatalf("contractor write scoped asset: %v", err)
	}
	if err := auth.AuthorizePath(ctx, acp.FileOpRead, allowedAsset); err != nil {
		t.Fatalf("contractor read scoped asset: %v", err)
	}
	handoffFile := filepath.Join(ws, ".office", "handoff", "CO-010", "handoff.yaml")
	if err := auth.AuthorizePath(ctx, acp.FileOpWrite, handoffFile); err != nil {
		t.Fatalf("contractor write own handoff: %v", err)
	}

	// Out-of-scope paths inside same worktree, other worktrees, desks, and prod src are denied.
	assertDenied(t, auth.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(wtPath, "internal", "hack.go")), false, "out-of-scope write")
	assertDenied(t, auth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(wtPath, "assets", ".env.local")), false, "forbidden glob")
	assertDenied(t, auth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".worktrees", "contractor-CO-011", "assets", "other.wav")), false, "other ticket worktree")
	assertDenied(t, auth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")), false, "peer desk")
	assertDenied(t, auth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, "src", "main.go")), false, "prod src")

	// Even if a caller misconfigures Policy globs to "**", TokenGrantChecker still enforces ScopeGlobs.
	broadPolicyAuth := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ActiveTickets: []string{"CO-010"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
		GrantChecker:  mgr.TokenGrantChecker(res.Token),
	})
	err = broadPolicyAuth.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(wtPath, "internal", "sneak.go"))
	assertDenied(t, err, false, "broad policy must still enforce grant scope_globs")
	if !errors.Is(err, ErrGrantScopeDenied) {
		t.Fatalf("expected ErrGrantScopeDenied, got %v", err)
	}

	// Token cannot be reused by a different contractor seat ID.
	impostor := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "other-contractor",
		Role:          RoleContractor,
		ActiveTickets: []string{"CO-010"},
		ReadGlobs:     []string{"assets/**"},
		WriteGlobs:    []string{"assets/**"},
		GrantChecker:  mgr.TokenGrantChecker(res.Token),
	})
	err = impostor.AuthorizePath(ctx, acp.FileOpRead, allowedAsset)
	assertDenied(t, err, false, "wrong seat using token")
	if !errors.Is(err, ErrGrantMismatch) {
		t.Fatalf("expected ErrGrantMismatch, got %v", err)
	}

	// Seat status updated to working while preserving profile info.
	seat, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatal(err)
	}
	if seat.Status != "working" || seat.ActiveTicketID != "CO-010" || seat.Role != "audio-specialist" || seat.ConversationID != "conv-audio-specialist-1" {
		t.Fatalf("seat = %+v", seat)
	}
}

func TestContractorEngage_OverBossCap_PausesSetupAndSendsCEOKnock(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ws, st, mgr := setupContractorFixture(t, 50.0, func() time.Time { return now })

	res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 125.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("Engage over Boss cap err = %v, want ErrCEOApprovalRequired", err)
	}
	if res.Status != store.ContractorGrantPendingCEO || res.Token != "" || res.KnockID == "" || res.Grant.ID == "" {
		t.Fatalf("unexpected pending result: %+v", res)
	}

	// Worktree must NOT be created while paused for CEO approval.
	wtPath := filepath.Join(ws, ".worktrees", "contractor-CO-010")
	if _, statErr := os.Stat(wtPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("worktree %s should not exist while paused for CEO approval, stat err = %v", wtPath, statErr)
	}

	// Knock must be queued in SQLite as pending blocked_on_ceo.
	knock, err := st.GetKnock(ctx, res.KnockID)
	if err != nil {
		t.Fatalf("GetKnock(%s): %v", res.KnockID, err)
	}
	if knock.Status != "pending" || knock.Category != "blocked_on_ceo" || knock.TicketID != "CO-010" || knock.SeatID != "boss" {
		t.Fatalf("knock = %+v", knock)
	}

	// Contractor seat remains idle with no active ticket.
	seat, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatal(err)
	}
	if seat.Status != "idle" || seat.ActiveTicketID != "" {
		t.Fatalf("seat should stay idle while paused: %+v", seat)
	}

	// Non-CEO cannot approve the pending grant.
	if _, err := mgr.ApprovePendingGrant(ctx, res.Grant.ID, "boss"); !errors.Is(err, store.ErrCEOOnly) {
		t.Fatalf("boss ApprovePendingGrant err = %v, want ErrCEOOnly", err)
	}

	// CEO approves the pending grant -> creates worktree, issues active token, resolves knock.
	approved, err := mgr.ApprovePendingGrant(ctx, res.Grant.ID, "ceo")
	if err != nil {
		t.Fatalf("ceo ApprovePendingGrant: %v", err)
	}
	if approved.Status != store.ContractorGrantActive || approved.Token == "" {
		t.Fatalf("approved = %+v", approved)
	}
	if _, statErr := os.Stat(wtPath); statErr != nil {
		t.Fatalf("expected worktree %s after CEO approval: %v", wtPath, statErr)
	}
	auth, err := mgr.AuthorizerForToken(ctx, approved.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken after CEO approval: %v", err)
	}
	if err := auth.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(wtPath, "assets", "theme.wav")); err != nil {
		t.Fatalf("contractor write after CEO approval: %v", err)
	}

	// Direct CEO approval over Boss cap succeeds immediately without a knock.
	direct, err := mgr.Engage(ctx, "audio-contractor", "CO-011", []string{"assets/**"}, 500.0, "ceo")
	if err != nil {
		t.Fatalf("CEO direct Engage over cap: %v", err)
	}
	if direct.Status != store.ContractorGrantActive || direct.Token == "" || direct.KnockID != "" {
		t.Fatalf("direct CEO engage = %+v", direct)
	}
}

func TestContractorEngage_ValidationAndSecurityBoundaries(t *testing.T) {
	ctx := context.Background()
	ws, _, mgr := setupContractorFixture(t, 50.0, nil)

	// Invalid config checks.
	if _, err := NewContractorManager(ContractorConfig{WorkspaceRoot: ws, Store: nil}); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("nil store err = %v, want ErrInvalidPolicy", err)
	}
	if _, err := NewContractorManager(ContractorConfig{WorkspaceRoot: ws, Store: mgr.store, BossBudgetCapUSD: -1}); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("negative cap err = %v, want ErrInvalidPolicy", err)
	}
	if _, err := NewContractorManager(ContractorConfig{WorkspaceRoot: ws, Store: mgr.store, GrantTTL: -time.Second}); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("negative TTL err = %v, want ErrInvalidPolicy", err)
	}

	// Bad Engage inputs.
	cases := []struct {
		name         string
		contractorID string
		ticketID     string
		globs        []string
		budget       float64
		approvedBy   string
		wantErr      error
	}{
		{"traversal ticket", "audio-contractor", "../evil", []string{"assets/**"}, 10, "boss", ErrInvalidPolicy},
		{"traversal contractor", "../evil", "CO-010", []string{"assets/**"}, 10, "boss", ErrInvalidPolicy},
		{"empty globs", "audio-contractor", "CO-010", nil, 10, "boss", ErrInvalidPolicy},
		{"invalid glob", "audio-contractor", "CO-010", []string{"../secret"}, 10, "boss", ErrInvalidPolicy},
		{"negative budget", "audio-contractor", "CO-010", []string{"assets/**"}, -5, "boss", ErrInvalidGrant},
		{"NaN budget", "audio-contractor", "CO-010", []string{"assets/**"}, math.NaN(), "boss", ErrInvalidGrant},
		{"unauthorized approver", "audio-contractor", "CO-010", []string{"assets/**"}, 10, "audio-contractor", ErrInvalidGrant},
		{"permanent seat as contractor", "backend-lead", "CO-010", []string{"assets/**"}, 10, "boss", ErrInvalidGrant},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := mgr.Engage(ctx, tc.contractorID, tc.ticketID, tc.globs, tc.budget, tc.approvedBy); !errors.Is(err, tc.wantErr) {
				t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}

	// Duplicate active ticket engagement rejected.
	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 10, "boss"); err != nil {
		t.Fatalf("first Engage: %v", err)
	}
	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 10, "boss"); !errors.Is(err, ErrGrantAlreadyActive) {
		t.Fatalf("duplicate Engage err = %v, want ErrGrantAlreadyActive", err)
	}
}

func readZipEntries(t *testing.T, zipPath string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("zip.OpenReader(%s): %v", zipPath, err)
	}
	defer zr.Close()

	entries := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, err)
		}
		entries[f.Name] = string(data)
	}
	return entries
}

func TestContractorRevokeOnClose_RevokesTokenArchivesAndDeletesWorktree(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 14, 30, 0, 0, time.UTC)
	ws, st, mgr := setupContractorFixture(t, 50.0, func() time.Time { return now })

	res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 30.0, "boss")
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	auth, err := mgr.AuthorizerForToken(ctx, res.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken: %v", err)
	}

	// Contractor produces files in the temporary worktree.
	assetFile := filepath.Join(res.WorktreePath, "assets", "sfx.wav")
	nestedFile := filepath.Join(res.WorktreePath, "assets", "sub", "notes.txt")
	if err := os.MkdirAll(filepath.Dir(nestedFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assetFile, []byte("RIFF-WAV-DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte("mastered at -14 LUFS"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Plant a symlink inside worktree on POSIX to prove archive skips symlinks and never leaks secrets.
	if runtime.GOOS != "windows" {
		outsideSecret := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outsideSecret, []byte("TOP-SECRET"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideSecret, filepath.Join(res.WorktreePath, "assets", "leak.txt")); err != nil {
			t.Fatal(err)
		}
	}

	// Contractor submits deliverable into Handoff Tray before ticket close.
	handoffDir := filepath.Join(ws, ".office", "handoff", "CO-010")
	if err := os.MkdirAll(handoffDir, 0o755); err != nil {
		t.Fatal(err)
	}
	handoffDeliverable := filepath.Join(handoffDir, "sfx.wav")
	handoffYAML := filepath.Join(handoffDir, "handoff.yaml")
	if err := os.WriteFile(handoffDeliverable, []byte("RIFF-WAV-DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(handoffYAML, []byte("ticket_id: CO-010\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Close ticket -> immediate revocation, archive, worktree deletion, audit event.
	rev, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose: %v", err)
	}
	if !rev.WorktreeRemoved || rev.ArchivePath == "" || len(rev.RevokedGrantIDs) != 1 || rev.RevokedGrantIDs[0] != res.Grant.ID {
		t.Fatalf("unexpected RevocationResult: %+v", rev)
	}
	if !strings.HasPrefix(rev.ArchiveRelPath, ".office/archives/tickets/CO-010/") || !strings.HasSuffix(rev.ArchiveRelPath, ".zip") {
		t.Fatalf("ArchiveRelPath = %q, want .office/archives/tickets/CO-010/*.zip", rev.ArchiveRelPath)
	}

	// Token is immediately revoked for both existing PathAuthorizer and new AuthorizerForToken calls.
	err = auth.AuthorizePath(ctx, acp.FileOpRead, assetFile)
	assertDenied(t, err, false, "revoked auth read worktree")
	if !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("expected ErrGrantRevoked on worktree read, got %v", err)
	}
	err = auth.AuthorizePath(ctx, acp.FileOpRead, handoffDeliverable)
	assertDenied(t, err, false, "revoked auth read handoff")
	if !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("expected ErrGrantRevoked on handoff read, got %v", err)
	}
	if _, err := mgr.AuthorizerForToken(ctx, res.Token); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("AuthorizerForToken after revoke err = %v, want ErrGrantRevoked", err)
	}

	// Active worktree directory is deleted.
	if _, statErr := os.Stat(res.WorktreePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected worktree %s to be deleted, stat err = %v", res.WorktreePath, statErr)
	}

	// Archive contains worktree files and excludes planted symlinks.
	entries := readZipEntries(t, rev.ArchivePath)
	if entries["assets/sfx.wav"] != "RIFF-WAV-DATA" || entries["assets/sub/notes.txt"] != "mastered at -14 LUFS" {
		t.Fatalf("unexpected zip entries: %+v", entries)
	}
	if _, leaked := entries["assets/leak.txt"]; leaked {
		t.Fatalf("symlink leak.txt was archived into %s", rev.ArchivePath)
	}

	// Deliverables in Handoff Tray remain intact.
	gotDeliverable, err := os.ReadFile(handoffDeliverable)
	if err != nil || string(gotDeliverable) != "RIFF-WAV-DATA" {
		t.Fatalf("handoff deliverable = (%q, %v), want RIFF-WAV-DATA", string(gotDeliverable), err)
	}

	// Contractor profile is preserved while status is reset to idle and active_ticket_id cleared.
	seat, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatal(err)
	}
	if seat.Status != "idle" || seat.ActiveTicketID != "" || seat.Role != "audio-specialist" || seat.Department != "Media" || seat.ConversationID != "conv-audio-specialist-1" {
		t.Fatalf("seat after RevokeOnClose = %+v", seat)
	}

	// Event log records contractor.access_revoked with archive_path and worktree_removed=true.
	events, err := st.EventsSinceSeq(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var foundRevoked bool
	for _, ev := range events {
		if ev.EventType == "contractor.access_revoked" && ev.EntityID == "CO-010" {
			foundRevoked = true
			var payload map[string]any
			if err := json.Unmarshal(ev.Payload, &payload); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if payload["archive_path"] != rev.ArchiveRelPath || payload["worktree_removed"] != true {
				t.Fatalf("unexpected contractor.access_revoked payload: %+v", payload)
			}
		}
	}
	if !foundRevoked {
		t.Fatalf("missing contractor.access_revoked event for CO-010")
	}

	// Calling RevokeOnClose a second time returns ErrGrantNotFound.
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); !errors.Is(err, ErrGrantNotFound) {
		t.Fatalf("second RevokeOnClose err = %v, want ErrGrantNotFound", err)
	}
}

func TestContractorRehire_BrandNewGrantZeroLeftoverFilesAndOldTokenStillRevoked(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	ws, _, mgr := setupContractorFixture(t, 50.0, func() time.Time { return now })

	// First engagement on CO-010.
	first, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("first Engage: %v", err)
	}
	firstAuth, err := mgr.AuthorizerForToken(ctx, first.Token)
	if err != nil {
		t.Fatalf("first AuthorizerForToken: %v", err)
	}
	oldFile := filepath.Join(first.WorktreePath, "assets", "old-track.wav")
	if err := os.MkdirAll(filepath.Dir(oldFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldFile, []byte("OLD-JOB-FILE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); err != nil {
		t.Fatalf("RevokeOnClose(CO-010): %v", err)
	}

	// Re-hire same contractor on a brand-new ticket CO-011.
	now = now.Add(5 * time.Minute)
	second, err := mgr.Engage(ctx, "audio-contractor", "CO-011", []string{"assets/**"}, 25.0, "boss")
	if err != nil {
		t.Fatalf("second Engage(CO-011): %v", err)
	}
	if second.Grant.ID == first.Grant.ID || second.Token == first.Token {
		t.Fatalf("re-hire must issue brand-new grant ID and token")
	}
	entries, err := os.ReadDir(second.WorktreePath)
	if err != nil || len(entries) != 0 {
		t.Fatalf("CO-011 worktree should be empty, got %d entries (err=%v)", len(entries), err)
	}
	secondAuth, err := mgr.AuthorizerForToken(ctx, second.Token)
	if err != nil {
		t.Fatalf("second AuthorizerForToken: %v", err)
	}
	if err := secondAuth.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(second.WorktreePath, "assets", "new.wav")); err != nil {
		t.Fatalf("secondAuth write CO-011: %v", err)
	}
	// New grant cannot touch old archive or old ticket.
	assertDenied(t, secondAuth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".office", "archives", "tickets", "CO-010", "any.zip")), false, "new grant read old archive")
	assertDenied(t, secondAuth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".office", "handoff", "CO-010", "handoff.yaml")), false, "new grant read old handoff")

	// Also re-hire same contractor on the SAME ticket CO-010:
	// zero leftover files, and firstAuth (old revoked token) MUST STILL be rejected!
	now = now.Add(5 * time.Minute)
	rehireSame, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 15.0, "boss")
	if err != nil {
		t.Fatalf("re-hire same ticket Engage(CO-010): %v", err)
	}
	if rehireSame.Grant.ID == first.Grant.ID || rehireSame.Token == first.Token {
		t.Fatalf("same-ticket re-hire must issue brand-new grant ID and token")
	}
	entriesSame, err := os.ReadDir(rehireSame.WorktreePath)
	if err != nil || len(entriesSame) != 0 {
		t.Fatalf("re-hired CO-010 worktree must have zero leftover files, got %d (err=%v)", len(entriesSame), err)
	}
	err = firstAuth.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(rehireSame.WorktreePath, "assets", "fresh.wav"))
	assertDenied(t, err, false, "old revoked token must remain denied after same-ticket re-hire")
	if !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("expected ErrGrantRevoked for reused old token, got %v", err)
	}
	rehireAuth, err := mgr.AuthorizerForToken(ctx, rehireSame.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken(rehireSame): %v", err)
	}
	if err := rehireAuth.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(rehireSame.WorktreePath, "assets", "fresh.wav")); err != nil {
		t.Fatalf("rehireAuth write CO-010: %v", err)
	}
}

func TestContractorGrantExpiration_TimeWindowEnforced(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	now := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	_, _, mgr := setupContractorFixture(t, 50.0, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})

	res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 10.0, "boss")
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	auth, err := mgr.AuthorizerForToken(ctx, res.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken: %v", err)
	}
	target := filepath.Join(res.WorktreePath, "assets", "clip.wav")
	if err := auth.AuthorizePath(ctx, acp.FileOpWrite, target); err != nil {
		t.Fatalf("before expiry: %v", err)
	}

	// Advance clock to exact expiry boundary (2h TTL).
	mu.Lock()
	now = now.Add(2 * time.Hour)
	mu.Unlock()

	err = auth.AuthorizePath(ctx, acp.FileOpRead, target)
	assertDenied(t, err, false, "expired grant read")
	if !errors.Is(err, ErrGrantExpired) {
		t.Fatalf("expected ErrGrantExpired, got %v", err)
	}
	if _, err := mgr.AuthorizerForToken(ctx, res.Token); !errors.Is(err, ErrGrantExpired) {
		t.Fatalf("AuthorizerForToken after expiry err = %v, want ErrGrantExpired", err)
	}
}

func TestContractorRevokeOnClose_PendingCEOGrant(t *testing.T) {
	ctx := context.Background()
	_, st, mgr := setupContractorFixture(t, 50.0, nil)

	res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 200.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("expected ErrCEOApprovalRequired, got %v", err)
	}

	rev, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose(pending): %v", err)
	}
	if rev.WorktreeRemoved || rev.ArchivePath != "" || len(rev.RevokedGrantIDs) != 1 {
		t.Fatalf("unexpected pending RevocationResult: %+v", rev)
	}
	knock, err := st.GetKnock(ctx, res.KnockID)
	if err != nil || knock.Status != "resolved" {
		t.Fatalf("pending knock after close = (%+v, %v), want resolved", knock, err)
	}
}

func TestContractorConcurrentAuthorizeAndRevokeRaceFree(t *testing.T) {
	ctx := context.Background()
	_, _, mgr := setupContractorFixture(t, 50.0, nil)

	res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 15.0, "boss")
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	auth, err := mgr.AuthorizerForToken(ctx, res.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken: %v", err)
	}
	target := filepath.Join(res.WorktreePath, "assets", "concurrent.wav")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}

	var revoked atomic.Bool
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				wasRevoked := revoked.Load()
				err := auth.AuthorizePath(ctx, acp.FileOpRead, target)
				if wasRevoked && !errors.Is(err, ErrGrantRevoked) {
					t.Errorf("post-revoke AuthorizePath = %v, want ErrGrantRevoked", err)
				}
			}
		}()
	}

	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); err != nil {
		t.Fatalf("RevokeOnClose: %v", err)
	}
	revoked.Store(true)
	wg.Wait()

	if err := auth.AuthorizePath(ctx, acp.FileOpRead, target); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("final post-revoke check = %v, want ErrGrantRevoked", err)
	}
}

func TestContractorMultiTicketPartialClose_KeepsSeatWorkingUntilLastClosed(t *testing.T) {
	ctx := context.Background()
	ws, st, mgr := setupContractorFixture(t, 50.0, nil)

	g10, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(CO-010): %v", err)
	}
	g11, err := mgr.Engage(ctx, "audio-contractor", "CO-011", []string{"assets/**"}, 25.0, "boss")
	if err != nil {
		t.Fatalf("Engage(CO-011): %v", err)
	}

	auth10, err := mgr.AuthorizerForToken(ctx, g10.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken(CO-010): %v", err)
	}
	auth11, err := mgr.AuthorizerForToken(ctx, g11.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken(CO-011): %v", err)
	}

	// Close the most recently engaged ticket (CO-011).
	if _, err := mgr.RevokeOnClose(ctx, "CO-011"); err != nil {
		t.Fatalf("RevokeOnClose(CO-011): %v", err)
	}

	// CO-011 token must be revoked, while CO-010 token remains active.
	if err := auth11.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".worktrees", "contractor-CO-011", "assets", "b.wav")); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("CO-011 token after close err = %v, want ErrGrantRevoked", err)
	}
	if err := auth10.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "a.wav")); err != nil {
		t.Fatalf("CO-010 token should stay active after CO-011 close: %v", err)
	}

	// Seat must remain working and point to the remaining active ticket (CO-010).
	seatMid, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatalf("GetSeat after partial close: %v", err)
	}
	if seatMid.Status != "working" || seatMid.ActiveTicketID != "CO-010" {
		t.Fatalf("seat after partial close = %+v, want status=working active_ticket_id=CO-010", seatMid)
	}

	// Closing the last active ticket (CO-010) flips the seat back to idle.
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); err != nil {
		t.Fatalf("RevokeOnClose(CO-010): %v", err)
	}
	seatEnd, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatalf("GetSeat after final close: %v", err)
	}
	if seatEnd.Status != "idle" || seatEnd.ActiveTicketID != "" {
		t.Fatalf("seat after final close = %+v, want status=idle active_ticket_id=''", seatEnd)
	}
}

func TestContractorConcurrentTwoManagers_LoseRacePreservesWinnerWorktree(t *testing.T) {
	ctx := context.Background()
	ws, st1, mgr1 := setupContractorFixture(t, 50.0, nil)
	// Open a second independent Store handle against the same SQLite DB to test
	// cross-instance / cross-connection serialization as well as shared-store races.
	st2, err := store.Open(ctx, st1.Path())
	if err != nil {
		t.Fatalf("store.Open(st2): %v", err)
	}
	t.Cleanup(func() { _ = st2.Close() })

	mgr2, err := NewContractorManager(ContractorConfig{
		WorkspaceRoot:    ws,
		Store:            st2,
		BossBudgetCapUSD: 50.0,
		GrantTTL:         2 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewContractorManager(mgr2): %v", err)
	}

	const iterations = 15
	for i := 0; i < iterations; i++ {
		tid := "CO-RACE-" + string(rune('A'+i))
		if _, err := st1.CreateTicket(ctx, store.Ticket{ID: tid, Title: "Race " + tid}, "boss"); err != nil {
			t.Fatalf("CreateTicket(%s): %v", tid, err)
		}

		type outcome struct {
			res EngagementResult
			err error
		}
		var (
			start = make(chan struct{})
			out   [2]outcome
			wg    sync.WaitGroup
		)
		wg.Add(2)
		for idx, mgr := range []*ContractorManager{mgr1, mgr2} {
			go func(idx int, m *ContractorManager) {
				defer wg.Done()
				<-start
				res, err := m.Engage(ctx, "audio-contractor", tid, []string{"assets/**"}, 20.0, "boss")
				out[idx] = outcome{res: res, err: err}
				if err == nil {
					marker := filepath.Join(res.WorktreePath, "assets", "winner.txt")
					if mkErr := os.MkdirAll(filepath.Dir(marker), 0o755); mkErr != nil {
						t.Errorf("iter %d mkdir winner asset: %v", i, mkErr)
						return
					}
					if wrErr := os.WriteFile(marker, []byte("owned-by-winner"), 0o644); wrErr != nil {
						t.Errorf("iter %d write winner asset: %v", i, wrErr)
					}
				}
			}(idx, mgr)
		}
		close(start)
		wg.Wait()

		var winner *EngagementResult
		var loserErr error
		wins := 0
		for _, o := range out {
			if o.err == nil {
				wins++
				r := o.res
				winner = &r
			} else {
				loserErr = o.err
			}
		}
		if wins != 1 {
			t.Fatalf("iter %d (%s): wins=%d, out0=%v, out1=%v; want exactly 1 winner", i, tid, wins, out[0].err, out[1].err)
		}
		if !errors.Is(loserErr, ErrGrantAlreadyActive) {
			t.Fatalf("iter %d (%s): loser err = %v, want ErrGrantAlreadyActive", i, tid, loserErr)
		}
		info, statErr := os.Stat(winner.WorktreePath)
		if statErr != nil || !info.IsDir() {
			t.Fatalf("iter %d (%s): winning worktree %s destroyed (info=%v err=%v)", i, tid, winner.WorktreePath, info, statErr)
		}
		data, readErr := os.ReadFile(filepath.Join(winner.WorktreePath, "assets", "winner.txt"))
		if readErr != nil || string(data) != "owned-by-winner" {
			t.Fatalf("iter %d (%s): winning marker file missing/corrupted (%q, %v)", i, tid, string(data), readErr)
		}
	}
}

func TestContractorConcurrentTwoManagers_ApprovePendingLoseRacePreservesWinnerWorktree(t *testing.T) {
	ctx := context.Background()
	ws, st, mgr1 := setupContractorFixture(t, 50.0, nil)
	mgr2, err := NewContractorManager(ContractorConfig{
		WorkspaceRoot:    ws,
		Store:            st,
		BossBudgetCapUSD: 50.0,
		GrantTTL:         2 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewContractorManager(mgr2): %v", err)
	}

	const iterations = 10
	for i := 0; i < iterations; i++ {
		tid := "CO-APPR-" + string(rune('A'+i))
		if _, err := st.CreateTicket(ctx, store.Ticket{ID: tid, Title: "Approve Race " + tid}, "boss"); err != nil {
			t.Fatalf("CreateTicket(%s): %v", tid, err)
		}

		// Queue two pending CEO grants for the same ticket.
		p1, err := mgr1.Engage(ctx, "audio-contractor", tid, []string{"assets/**"}, 120.0, "boss")
		if !errors.Is(err, ErrCEOApprovalRequired) {
			t.Fatalf("iter %d pending 1 err = %v, want ErrCEOApprovalRequired", i, err)
		}
		p2, err := mgr2.Engage(ctx, "audio-contractor", tid, []string{"assets/**"}, 130.0, "boss")
		if !errors.Is(err, ErrCEOApprovalRequired) {
			t.Fatalf("iter %d pending 2 err = %v, want ErrCEOApprovalRequired", i, err)
		}

		type outcome struct {
			res EngagementResult
			err error
		}
		var (
			start = make(chan struct{})
			out   [2]outcome
			wg    sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			res, err := mgr1.ApprovePendingGrant(ctx, p1.Grant.ID, "ceo")
			out[0] = outcome{res: res, err: err}
		}()
		go func() {
			defer wg.Done()
			<-start
			res, err := mgr2.ApprovePendingGrant(ctx, p2.Grant.ID, "ceo")
			out[1] = outcome{res: res, err: err}
		}()
		close(start)
		wg.Wait()

		var winner *EngagementResult
		var loserErr error
		wins := 0
		for _, o := range out {
			if o.err == nil {
				wins++
				r := o.res
				winner = &r
			} else {
				loserErr = o.err
			}
		}
		if wins != 1 {
			t.Fatalf("iter %d (%s): wins=%d, out0=%v, out1=%v; want exactly 1 winner", i, tid, wins, out[0].err, out[1].err)
		}
		if !errors.Is(loserErr, ErrGrantAlreadyActive) {
			t.Fatalf("iter %d (%s): loser err = %v, want ErrGrantAlreadyActive", i, tid, loserErr)
		}
		info, statErr := os.Stat(winner.WorktreePath)
		if statErr != nil || !info.IsDir() {
			t.Fatalf("iter %d (%s): winning approved worktree %s destroyed (info=%v err=%v)", i, tid, winner.WorktreePath, info, statErr)
		}
	}
}

func TestContractorWorktreeSetupFailure_RollsBackGrantWithoutTouchingOtherTickets(t *testing.T) {
	ctx := context.Background()
	ws, st, mgr := setupContractorFixture(t, 50.0, nil)

	// Engage CO-010 first so the contractor already has an active ticket.
	active10, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(CO-010): %v", err)
	}

	// Plant a regular file at .worktrees/contractor-CO-012 so prepareCleanWorktree must fail.
	badPath := filepath.Join(ws, ".worktrees", "contractor-CO-012")
	if err := os.WriteFile(badPath, []byte("not-a-dir"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-012", []string{"assets/**"}, 20.0, "boss"); err == nil {
		t.Fatalf("Engage(CO-012) unexpectedly succeeded despite non-directory worktree path")
	}

	// No active grant should remain for CO-012.
	if _, err := st.GetActiveContractorGrantByTicket(ctx, "CO-012"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetActiveContractorGrantByTicket(CO-012) = %v, want store.ErrNotFound", err)
	}

	// Seat must still be working on CO-010 (not flipped to idle or left pointing at CO-012).
	seat, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatal(err)
	}
	if seat.Status != "working" || seat.ActiveTicketID != "CO-010" {
		t.Fatalf("seat after failed CO-012 setup = %+v, want working on CO-010", seat)
	}

	// CO-010 worktree must remain untouched.
	if info, err := os.Stat(active10.WorktreePath); err != nil || !info.IsDir() {
		t.Fatalf("CO-010 worktree missing after failed CO-012 setup: info=%v err=%v", info, err)
	}

	// Same rollback guarantee for ApprovePendingGrant when prepareCleanWorktree fails.
	pending, err := mgr.Engage(ctx, "audio-contractor", "CO-012", []string{"assets/**"}, 200.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("pending Engage(CO-012) err = %v, want ErrCEOApprovalRequired", err)
	}
	if _, err := mgr.ApprovePendingGrant(ctx, pending.Grant.ID, "ceo"); err == nil {
		t.Fatalf("ApprovePendingGrant(CO-012) unexpectedly succeeded despite non-directory worktree path")
	}
	if _, err := st.GetActiveContractorGrantByTicket(ctx, "CO-012"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetActiveContractorGrantByTicket(CO-012) after failed approve = %v, want store.ErrNotFound", err)
	}
	seatAfterApproveFail, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatal(err)
	}
	if seatAfterApproveFail.Status != "working" || seatAfterApproveFail.ActiveTicketID != "CO-010" {
		t.Fatalf("seat after failed approve setup = %+v, want working on CO-010", seatAfterApproveFail)
	}
}
