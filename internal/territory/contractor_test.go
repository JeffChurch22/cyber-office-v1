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
	"slices"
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

func TestContractorRevokeOnClose_FailedArchiveRetryAndReengageProtection(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	ws, st, mgr := setupContractorFixture(t, 50.0, func() time.Time { return now })

	// 1. Engage contractor and write deliverable inside the temporary worktree.
	first, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 25.0, "boss")
	if err != nil {
		t.Fatalf("Engage(CO-010): %v", err)
	}
	deliverable := filepath.Join(first.WorktreePath, "assets", "deliverable.wav")
	if err := os.MkdirAll(filepath.Dir(deliverable), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deliverable, []byte("UNARCHIVED-MASTER"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Block .office/archives with a regular file so RevokeOnClose fails during archival
	// after already revoking the grant in SQLite.
	archivesBlocker := filepath.Join(ws, ".office", "archives")
	if err := os.WriteFile(archivesBlocker, []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); err == nil {
		t.Fatalf("RevokeOnClose unexpectedly succeeded while .office/archives was blocked")
	}

	// Access must already be revoked immediately even though archival failed.
	if _, err := mgr.AuthorizerForToken(ctx, first.Token); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("AuthorizerForToken after failed-archive revoke = %v, want ErrGrantRevoked", err)
	}

	// 3. Attempting to re-Engage while the non-empty un-archived worktree still sits on disk
	// MUST fail cleanly and MUST NOT delete the un-archived deliverable.
	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss"); err == nil {
		t.Fatalf("Engage succeeded and wiped un-archived leftover worktree; want error")
	}
	gotData, readErr := os.ReadFile(deliverable)
	if readErr != nil || string(gotData) != "UNARCHIVED-MASTER" {
		t.Fatalf("un-archived deliverable lost after refused Engage: data=%q err=%v", string(gotData), readErr)
	}
	if _, err := st.GetActiveContractorGrantByTicket(ctx, "CO-010"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("failed Engage left active grant behind: err=%v", err)
	}

	// 4. Unblock .office/archives and retry RevokeOnClose (pure retry with 0 active/pending grants).
	if err := os.Remove(archivesBlocker); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	retryRev, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("retry RevokeOnClose(CO-010) failed: %v", err)
	}
	if !retryRev.WorktreeRemoved || retryRev.ArchivePath == "" || retryRev.ArchiveRelPath == "" {
		t.Fatalf("unexpected retry RevocationResult: %+v", retryRev)
	}
	if _, statErr := os.Stat(first.WorktreePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("worktree still exists after retry RevokeOnClose: %v", statErr)
	}
	entries := readZipEntries(t, retryRev.ArchivePath)
	if entries["assets/deliverable.wav"] != "UNARCHIVED-MASTER" {
		t.Fatalf("retry archive missing deliverable: %+v", entries)
	}
	storedFirst, err := st.GetContractorGrant(ctx, first.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant(%s): %v", first.Grant.ID, err)
	}
	if storedFirst.ArchivePath != retryRev.ArchiveRelPath {
		t.Fatalf("original revoked grant archive_path = %q, want %q", storedFirst.ArchivePath, retryRev.ArchiveRelPath)
	}

	// 5. Calling RevokeOnClose again after completed cleanup returns ErrGrantNotFound.
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); !errors.Is(err, ErrGrantNotFound) {
		t.Fatalf("post-cleanup RevokeOnClose err = %v, want ErrGrantNotFound", err)
	}

	// 6. Now re-hiring succeeds with a brand-new empty worktree.
	now = now.Add(time.Minute)
	rehire, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("re-hire Engage after completed retry cleanup: %v", err)
	}
	rehireEntries, err := os.ReadDir(rehire.WorktreePath)
	if err != nil || len(rehireEntries) != 0 {
		t.Fatalf("re-hired worktree should be empty, got %d entries (err=%v)", len(rehireEntries), err)
	}
}

func TestContractorRevokeOnClose_RetryWithPendingGrantRecordsArchiveOnOriginalWorktreeGrant(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 17, 30, 0, 0, time.UTC)
	ws, st, mgr := setupContractorFixture(t, 50.0, func() time.Time { return now })

	first, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 25.0, "boss")
	if err != nil {
		t.Fatalf("Engage(CO-010): %v", err)
	}
	deliverable := filepath.Join(first.WorktreePath, "assets", "track.wav")
	if err := os.MkdirAll(filepath.Dir(deliverable), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deliverable, []byte("TRACK-DATA"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fail first RevokeOnClose during archive.
	archivesBlocker := filepath.Join(ws, ".office", "archives")
	if err := os.WriteFile(archivesBlocker, []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); err == nil {
		t.Fatalf("expected RevokeOnClose failure when archives blocked")
	}

	// Queue a pending_ceo grant (which has empty worktree_path) before retrying RevokeOnClose.
	pending, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 200.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("pending Engage err = %v, want ErrCEOApprovalRequired", err)
	}

	// Unblock archives and retry RevokeOnClose.
	if err := os.Remove(archivesBlocker); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	rev, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("retry RevokeOnClose: %v", err)
	}
	if !rev.WorktreeRemoved || rev.ArchiveRelPath == "" {
		t.Fatalf("unexpected RevocationResult: %+v", rev)
	}

	// The original worktree-owning grant MUST get archive_path, while the pending grant stays empty.
	g1, err := st.GetContractorGrant(ctx, first.Grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g1.ArchivePath != rev.ArchiveRelPath {
		t.Fatalf("original worktree grant archive_path = %q, want %q", g1.ArchivePath, rev.ArchiveRelPath)
	}
	g2, err := st.GetContractorGrant(ctx, pending.Grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g2.Status != store.ContractorGrantRevoked || g2.ArchivePath != "" {
		t.Fatalf("pending grant after close = %+v, want revoked with empty archive_path", g2)
	}
}

func TestContractorGrantExpiration_TransitionsStatusReconcilesSeatAndPreservesOpenWorktree(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	now := time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)
	_, st, mgr := setupContractorFixture(t, 50.0, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})

	// 1. Engage on CO-010 and create in-progress work in the open worktree.
	first, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("first Engage: %v", err)
	}
	auth1, err := mgr.AuthorizerForToken(ctx, first.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken(first): %v", err)
	}
	wipFile := filepath.Join(first.WorktreePath, "assets", "wip.wav")
	if err := os.MkdirAll(filepath.Dir(wipFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wipFile, []byte("IN-PROGRESS-WORK"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Advance clock past TTL (2h).
	mu.Lock()
	now = now.Add(2*time.Hour + time.Minute)
	mu.Unlock()

	// Auth check fails with ErrGrantExpired AND transitions SQLite row to expired + seat to idle.
	if err := auth1.AuthorizePath(ctx, acp.FileOpRead, wipFile); !errors.Is(err, ErrGrantExpired) {
		t.Fatalf("expired auth1 err = %v, want ErrGrantExpired", err)
	}
	g1After, err := st.GetContractorGrant(ctx, first.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant(g1): %v", err)
	}
	if g1After.Status != store.ContractorGrantExpired {
		t.Fatalf("g1 status after expiry = %q, want %q", g1After.Status, store.ContractorGrantExpired)
	}
	seatIdle, err := st.GetSeat(ctx, "audio-contractor")
	if err != nil {
		t.Fatalf("GetSeat after expiry: %v", err)
	}
	if seatIdle.Status != "idle" || seatIdle.ActiveTicketID != "" {
		t.Fatalf("seat after expiry = %+v, want idle with empty active_ticket_id", seatIdle)
	}

	// 3. Re-Engage on the still-open ticket MUST succeed and preserve in-progress worktree files.
	second, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("re-Engage after expiry: %v", err)
	}
	if second.Grant.ID == first.Grant.ID || second.Token == first.Token {
		t.Fatalf("re-Engage must issue brand-new grant ID and token")
	}
	gotWIP, err := os.ReadFile(wipFile)
	if err != nil || string(gotWIP) != "IN-PROGRESS-WORK" {
		t.Fatalf("open worktree file lost after expiry re-Engage: data=%q err=%v", string(gotWIP), err)
	}

	// Old expired token stays rejected; new token works.
	if err := auth1.AuthorizePath(ctx, acp.FileOpRead, wipFile); !errors.Is(err, ErrGrantExpired) {
		t.Fatalf("old expired token after renewal = %v, want ErrGrantExpired", err)
	}
	auth2, err := mgr.AuthorizerForToken(ctx, second.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken(second): %v", err)
	}
	if err := auth2.AuthorizePath(ctx, acp.FileOpWrite, wipFile); err != nil {
		t.Fatalf("renewed token write wipFile: %v", err)
	}

	// 4. Advance clock past second grant's TTL WITHOUT calling AuthorizePath first,
	// then call Engage directly -> must auto-expire g2 and succeed preserving wip.wav.
	mu.Lock()
	now = now.Add(2*time.Hour + time.Minute)
	mu.Unlock()

	third, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("direct re-Engage over unvisited expired grant: %v", err)
	}
	g2After, err := st.GetContractorGrant(ctx, second.Grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g2After.Status != store.ContractorGrantExpired {
		t.Fatalf("g2 status = %q, want %q", g2After.Status, store.ContractorGrantExpired)
	}
	if gotWIP, err := os.ReadFile(wipFile); err != nil || string(gotWIP) != "IN-PROGRESS-WORK" {
		t.Fatalf("open worktree file lost after third Engage: data=%q err=%v", string(gotWIP), err)
	}

	// 5. Advance clock past third grant's TTL, then close ticket via RevokeOnClose:
	// must archive wip.wav, delete worktree, record archive_path on expired grants, and leave clean slate for re-hire.
	mu.Lock()
	now = now.Add(2*time.Hour + time.Minute)
	mu.Unlock()
	if _, err := mgr.AuthorizerForToken(ctx, third.Token); !errors.Is(err, ErrGrantExpired) {
		t.Fatalf("third token after expiry = %v, want ErrGrantExpired", err)
	}
	rev, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose on expired open worktree: %v", err)
	}
	if !rev.WorktreeRemoved || rev.ArchivePath == "" {
		t.Fatalf("unexpected RevocationResult on expired open worktree: %+v", rev)
	}
	entries := readZipEntries(t, rev.ArchivePath)
	if entries["assets/wip.wav"] != "IN-PROGRESS-WORK" {
		t.Fatalf("archive after expired close missing wip.wav: %+v", entries)
	}
	g3After, err := st.GetContractorGrant(ctx, third.Grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g3After.ArchivePath != rev.ArchiveRelPath {
		t.Fatalf("expired grant g3 archive_path = %q, want %q", g3After.ArchivePath, rev.ArchiveRelPath)
	}

	// Re-hiring after close must have zero leftover files.
	rehire, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("re-hire after expired-close: %v", err)
	}
	rehireEntries, err := os.ReadDir(rehire.WorktreePath)
	if err != nil || len(rehireEntries) != 0 {
		t.Fatalf("re-hired worktree after close must be empty, got %d entries (err=%v)", len(rehireEntries), err)
	}
}

func TestContractorApprovePendingGrant_RejectsBouncedOrInvalidKnock(t *testing.T) {
	ctx := context.Background()
	_, st, mgr := setupContractorFixture(t, 50.0, nil)

	pending, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 250.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("Engage over cap err = %v, want ErrCEOApprovalRequired", err)
	}
	if _, err := st.ResolveKnock(ctx, pending.KnockID, "bounced", "budget rejected by CEO", "ceo"); err != nil {
		t.Fatalf("ResolveKnock(bounced): %v", err)
	}
	if _, err := mgr.ApprovePendingGrant(ctx, pending.Grant.ID, "ceo"); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("ApprovePendingGrant after bounced knock err = %v, want ErrInvalidGrant", err)
	}
}

func TestContractorConcurrentTwoManagers_EngageAndApproveVsRevokeOnClose(t *testing.T) {
	ctx := context.Background()
	ws, st1, mgr1 := setupContractorFixture(t, 50.0, nil)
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

	t.Run("Engage_vs_RevokeOnClose", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			tid := "CO-EVR-" + string(rune('A'+i))
			if _, err := st1.CreateTicket(ctx, store.Ticket{ID: tid, Title: tid}, "boss"); err != nil {
				t.Fatalf("CreateTicket(%s): %v", tid, err)
			}

			var (
				start  = make(chan struct{})
				wg     sync.WaitGroup
				engRes EngagementResult
				engErr error
				revErr error
			)
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				engRes, engErr = mgr1.Engage(ctx, "audio-contractor", tid, []string{"assets/**"}, 20.0, "boss")
			}()
			go func() {
				defer wg.Done()
				<-start
				_, revErr = mgr2.RevokeOnClose(ctx, tid)
			}()
			close(start)
			wg.Wait()

			if engErr != nil {
				t.Fatalf("iter %d: unexpected Engage error: %v", i, engErr)
			}
			if revErr == nil {
				// RevokeOnClose MUST have run AFTER Engage completed -> grant revoked & worktree removed.
				g, gErr := st1.GetContractorGrant(ctx, engRes.Grant.ID)
				if gErr != nil {
					t.Fatalf("iter %d: GetContractorGrant: %v", i, gErr)
				}
				if g.Status != store.ContractorGrantRevoked {
					t.Fatalf("iter %d: both returned nil but grant status = %q, want revoked", i, g.Status)
				}
				if _, statErr := os.Stat(engRes.WorktreePath); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("iter %d: grant revoked after Engage but worktree still exists: %v", i, statErr)
				}
			} else if errors.Is(revErr, ErrGrantNotFound) {
				// RevokeOnClose ran before Engage, so Engage's grant must be active & live.
				if _, authErr := mgr1.AuthorizerForToken(ctx, engRes.Token); authErr != nil {
					t.Fatalf("iter %d: Engage succeeded but token unusable: %v", i, authErr)
				}
				if info, statErr := os.Stat(engRes.WorktreePath); statErr != nil || !info.IsDir() {
					t.Fatalf("iter %d: Engage succeeded but worktree missing: %v", i, statErr)
				}
			} else {
				t.Fatalf("iter %d: unexpected RevokeOnClose error: %v", i, revErr)
			}
		}
	})

	t.Run("ApprovePendingGrant_vs_RevokeOnClose", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			tid := "CO-AVR-" + string(rune('A'+i))
			if _, err := st1.CreateTicket(ctx, store.Ticket{ID: tid, Title: tid}, "boss"); err != nil {
				t.Fatalf("CreateTicket(%s): %v", tid, err)
			}
			pending, err := mgr1.Engage(ctx, "audio-contractor", tid, []string{"assets/**"}, 120.0, "boss")
			if !errors.Is(err, ErrCEOApprovalRequired) {
				t.Fatalf("iter %d pending Engage: %v", i, err)
			}

			var (
				start  = make(chan struct{})
				wg     sync.WaitGroup
				appRes EngagementResult
				appErr error
				revErr error
			)
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				appRes, appErr = mgr1.ApprovePendingGrant(ctx, pending.Grant.ID, "ceo")
			}()
			go func() {
				defer wg.Done()
				<-start
				_, revErr = mgr2.RevokeOnClose(ctx, tid)
			}()
			close(start)
			wg.Wait()

			if revErr != nil {
				t.Fatalf("iter %d: unexpected RevokeOnClose error on pending grant: %v", i, revErr)
			}
			if appErr == nil {
				// Approve ran before RevokeOnClose -> grant MUST be revoked and worktree absent.
				g, gErr := st1.GetContractorGrant(ctx, appRes.Grant.ID)
				if gErr != nil {
					t.Fatalf("iter %d: GetContractorGrant: %v", i, gErr)
				}
				if g.Status != store.ContractorGrantRevoked {
					t.Fatalf("iter %d: both returned nil but grant status = %q, want revoked", i, g.Status)
				}
				if _, statErr := os.Stat(appRes.WorktreePath); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("iter %d: approved grant revoked but orphan worktree remains: %v", i, statErr)
				}
			} else if errors.Is(appErr, ErrInvalidGrant) {
				// RevokeOnClose ran before ApprovePendingGrant -> pending grant revoked, no worktree.
				g, gErr := st1.GetContractorGrant(ctx, pending.Grant.ID)
				if gErr != nil {
					t.Fatalf("iter %d: GetContractorGrant(pending): %v", i, gErr)
				}
				if g.Status != store.ContractorGrantRevoked {
					t.Fatalf("iter %d: expected pending grant revoked, got %q", i, g.Status)
				}
			} else {
				t.Fatalf("iter %d: unexpected ApprovePendingGrant error: %v", i, appErr)
			}
		}
	})
}

func TestContractorEnsureRealDir_ConcurrentFirstCreate(t *testing.T) {
	ws := t.TempDir()
	const workers = 16
	start := make(chan struct{})
	errCh := make(chan error, workers*2)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, err := ensureRealDir(ws, ".office", "locks")
			errCh <- err
		}()
		go func() {
			defer wg.Done()
			<-start
			_, err := ensureRealDir(ws, ".worktrees")
			errCh <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent ensureRealDir failed: %v", err)
		}
	}
}

func TestContractorAcquireTicketMutex_Cancelable(t *testing.T) {
	key := t.TempDir() + "\x00CO-LOCK-CANCEL"
	unlock, err := acquireTicketMutex(context.Background(), key)
	if err != nil {
		t.Fatalf("acquireTicketMutex(holder): %v", err)
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, waitErr := acquireTicketMutex(waitCtx, key)
	elapsed := time.Since(start)
	if !errors.Is(waitErr, context.DeadlineExceeded) {
		t.Fatalf("acquireTicketMutex(waiter) err = %v, want context.DeadlineExceeded", waitErr)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("canceled lock wait took too long: %v", elapsed)
	}
	unlock()

	ticketMuRegistryMu.Lock()
	_, stillPresent := ticketMuRegistry[key]
	ticketMuRegistryMu.Unlock()
	if stillPresent {
		t.Fatalf("expected ticketMuRegistry entry for %q to be cleaned up", key)
	}
}

func TestContractorRevokeOnClose_TwoPhaseRecoveryAndNoCrossGrantStamping(t *testing.T) {
	ctx := context.Background()
	ws, st, mgr := setupContractorFixture(t, 50.0, nil)

	// Subcase 1: Simulate a grant-tagged archive already on disk with DB
	// archive_path still empty and worktree removed. Retry must recover it.
	eng1, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(1): %v", err)
	}
	if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "system"); err != nil {
		t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
	}
	archDir, err := ensureRealDir(ws, ".office", "archives", "tickets", "CO-010")
	if err != nil {
		t.Fatalf("ensureRealDir(archive): %v", err)
	}
	archName := "contractor-CO-010-20261230T050000Z-" + eng1.Grant.ID + ".zip"
	if err := os.WriteFile(filepath.Join(archDir, archName), []byte("stub-zip"), 0o644); err != nil {
		t.Fatalf("WriteFile(stub zip): %v", err)
	}
	if err := os.RemoveAll(eng1.WorktreePath); err != nil {
		t.Fatalf("RemoveAll(worktree): %v", err)
	}

	retryRes, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose(retry recover): %v", err)
	}
	wantRel := ".office/archives/tickets/CO-010/" + archName
	if retryRes.ArchiveRelPath != wantRel {
		t.Fatalf("recovered ArchiveRelPath = %q, want %q", retryRes.ArchiveRelPath, wantRel)
	}
	g1After, err := st.GetContractorGrant(ctx, eng1.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant(g1): %v", err)
	}
	if g1After.ArchivePath != wantRel {
		t.Fatalf("g1.ArchivePath = %q, want %q", g1After.ArchivePath, wantRel)
	}

	// Subcase 2: Older revoked grant with empty archive_path and NO zip on disk
	// must NOT be stamped with a newer grant's archive on close.
	if _, err := st.CreateTicket(ctx, store.Ticket{ID: "CO-ARCHIVE-ISO", Title: "CO-ARCHIVE-ISO"}, "boss"); err != nil {
		t.Fatalf("CreateTicket(CO-ARCHIVE-ISO): %v", err)
	}
	oldEng, err := mgr.Engage(ctx, "audio-contractor", "CO-ARCHIVE-ISO", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(old): %v", err)
	}
	if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-ARCHIVE-ISO", "system"); err != nil {
		t.Fatalf("Revoke(old): %v", err)
	}
	if err := os.RemoveAll(oldEng.WorktreePath); err != nil {
		t.Fatalf("RemoveAll(old wt): %v", err)
	}
	newEng, err := mgr.Engage(ctx, "audio-contractor", "CO-ARCHIVE-ISO", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(new): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(newEng.WorktreePath, "assets"), 0o755); err != nil {
		t.Fatalf("MkdirAll(assets): %v", err)
	}
	if err := os.WriteFile(filepath.Join(newEng.WorktreePath, "assets", "b.wav"), []byte("audio-b"), 0o644); err != nil {
		t.Fatalf("WriteFile(b.wav): %v", err)
	}
	revNew, err := mgr.RevokeOnClose(ctx, "CO-ARCHIVE-ISO")
	if err != nil {
		t.Fatalf("RevokeOnClose(new): %v", err)
	}
	if revNew.ArchiveRelPath == "" {
		t.Fatal("expected non-empty archive for new grant")
	}
	oldAfter, err := st.GetContractorGrant(ctx, oldEng.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant(old): %v", err)
	}
	if oldAfter.ArchivePath != "" {
		t.Fatalf("old grant was stamped with newer grant's archive: got %q, want empty", oldAfter.ArchivePath)
	}
	newAfter, err := st.GetContractorGrant(ctx, newEng.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant(new): %v", err)
	}
	if newAfter.ArchivePath != revNew.ArchiveRelPath {
		t.Fatalf("new grant archive = %q, want %q", newAfter.ArchivePath, revNew.ArchiveRelPath)
	}
}

func TestContractorFailedSetupRollback_ClearsWorktreePathAndPreservesExpiredOwner(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	_, st, mgr := setupContractorFixture(t, 50.0, clock)

	eng1, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(1): %v", err)
	}
	assetPath := filepath.Join(eng1.WorktreePath, "assets", "wip.wav")
	if err := os.MkdirAll(filepath.Dir(assetPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(assetPath, []byte("in-progress"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Expire eng1 without closing.
	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}

	// Simulate a failed renewal setup row rolled back with worktree_setup_failed.
	failedGrant := store.ContractorGrant{
		ID:               "cg-failed-setup",
		ContractorID:     "audio-contractor",
		TicketID:         "CO-010",
		TokenHash:        hashGrantToken("cg_failed_setup_token"),
		ScopeGlobs:       []string{"assets/**"},
		BudgetCeilingUSD: 20.0,
		ApprovedBy:       "boss",
		Status:           store.ContractorGrantActive,
		WorktreePath:     ".worktrees/contractor-CO-010",
		ExpiresAt:        now.Add(2 * time.Hour),
	}
	if _, err := st.CreateContractorGrant(ctx, failedGrant, "boss"); err != nil {
		t.Fatalf("CreateContractorGrant(failed): %v", err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if rbErr := mgr.rollbackGrantSetup(canceledCtx, failedGrant.ID, "boss"); rbErr != nil {
		t.Fatalf("rollbackGrantSetup with canceled ctx failed: %v", rbErr)
	}
	storedFailed, err := st.GetContractorGrant(ctx, failedGrant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant(failed): %v", err)
	}
	if storedFailed.Status != store.ContractorGrantRevoked || storedFailed.WorktreePath != "" {
		t.Fatalf("failed setup grant = {status:%q worktree:%q}, want {revoked, \"\"}", storedFailed.Status, storedFailed.WorktreePath)
	}

	preserve, err := mgr.shouldPreserveOpenWorktree(ctx, "CO-010", "audio-contractor")
	if err != nil {
		t.Fatalf("shouldPreserveOpenWorktree: %v", err)
	}
	if !preserve {
		t.Fatal("expected shouldPreserveOpenWorktree=true after failed setup rollback")
	}

	// Next renewal must succeed and keep the in-progress file.
	eng2, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(2 renewal): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(eng2.WorktreePath, "assets", "wip.wav"))
	if err != nil || string(data) != "in-progress" {
		t.Fatalf("expected preserved wip.wav, got %q (err=%v)", string(data), err)
	}
}

func TestContractorWriteLock_BlocksDuringTicketLockAndCancels(t *testing.T) {
	ctx := context.Background()
	ws, _, mgr := setupContractorFixture(t, 50.0, nil)
	eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	auth, err := mgr.AuthorizerForToken(ctx, eng.Token)
	if err != nil {
		t.Fatalf("AuthorizerForToken: %v", err)
	}

	target := filepath.Join(eng.WorktreePath, "assets", "locked.wav")
	unlockHolder, err := lockTicketOperation(ctx, ws, "CO-010")
	if err != nil {
		t.Fatalf("lockTicketOperation: %v", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	if _, lockErr := auth.LockWrite(waitCtx, target); !errors.Is(lockErr, context.DeadlineExceeded) {
		unlockHolder()
		t.Fatalf("LockWrite while ticket locked err = %v, want context.DeadlineExceeded", lockErr)
	}

	unlockHolder()

	unlockWrite, err := auth.LockWrite(ctx, target)
	if err != nil {
		t.Fatalf("LockWrite after release: %v", err)
	}
	unlockWrite()
}

func TestContractorPrepareAndVerifyWorktree_PreservesFilesOnExpiryDuringSetup(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	_, st, mgr := setupContractorFixture(t, 50.0, clock)

	eng1, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage(1): %v", err)
	}
	wipFile := filepath.Join(eng1.WorktreePath, "assets", "keep.wav")
	if err := os.MkdirAll(filepath.Dir(wipFile), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(wipFile, []byte("keep-me"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Expire eng1 cleanly.
	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}

	// Simulate an already-expired renewal grant passed into prepareAndVerifyWorktree.
	expiredRenewal := store.ContractorGrant{
		ID:               "cg-expired-renewal",
		ContractorID:     "audio-contractor",
		TicketID:         "CO-010",
		TokenHash:        hashGrantToken("cg_expired_renewal"),
		ScopeGlobs:       []string{"assets/**"},
		BudgetCeilingUSD: 20.0,
		ApprovedBy:       "boss",
		Status:           store.ContractorGrantActive,
		WorktreePath:     ".worktrees/contractor-CO-010",
		ExpiresAt:        now.Add(1 * time.Second),
	}
	if _, err := st.CreateContractorGrant(ctx, expiredRenewal, "boss"); err != nil {
		t.Fatalf("CreateContractorGrant: %v", err)
	}
	if _, err := st.ExpireContractorGrantByID(ctx, expiredRenewal.ID, now.Add(2*time.Second), "system"); err != nil {
		t.Fatalf("ExpireContractorGrantByID: %v", err)
	}

	if _, _, err := mgr.prepareAndVerifyWorktree(ctx, expiredRenewal.ID, "CO-010", "boss", true); !errors.Is(err, ErrGrantExpired) {
		t.Fatalf("prepareAndVerifyWorktree err = %v, want ErrGrantExpired", err)
	}

	data, err := os.ReadFile(wipFile)
	if err != nil || string(data) != "keep-me" {
		t.Fatalf("expected keep.wav to be preserved, got %q (err=%v)", string(data), err)
	}
}

func TestContractorRevokeOnClose_SupersededExpiredGrantSettlesCleanly(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	eng1, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage #1: %v", err)
	}
	wipFile := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "keep.wav")
	if err := os.MkdirAll(filepath.Dir(wipFile), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(wipFile, []byte("preserved-audio"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Expire grant A, then renew with grant B keeping the same worktree.
	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}
	eng2, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage #2 (renewal): %v", err)
	}

	res, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose #1: %v", err)
	}
	if !res.WorktreeRemoved || res.ArchivePath == "" {
		t.Fatalf("unexpected close result: %+v", res)
	}
	if entries := readZipEntries(t, res.ArchivePath); entries["assets/keep.wav"] != "preserved-audio" {
		t.Fatalf("zip missing preserved work: %+v", entries)
	}

	eventsBefore, err := st.EventsSinceSeq(ctx, 0)
	if err != nil {
		t.Fatalf("EventsSinceSeq: %v", err)
	}
	revokedCountBefore := 0
	for _, ev := range eventsBefore {
		if ev.EventType == "contractor.access_revoked" && ev.EntityID == "CO-010" {
			revokedCountBefore++
		}
	}
	if revokedCountBefore != 1 {
		t.Fatalf("expected 1 contractor.access_revoked event after close, got %d", revokedCountBefore)
	}

	// Subsequent close retries must return ErrGrantNotFound and append zero empty events.
	for i := 0; i < 2; i++ {
		if _, err := mgr.RevokeOnClose(ctx, "CO-010"); !errors.Is(err, ErrGrantNotFound) {
			t.Fatalf("retry #%d: err = %v, want ErrGrantNotFound (grants=%s, %s)", i+1, err, eng1.Grant.ID, eng2.Grant.ID)
		}
	}

	eventsAfter, err := st.EventsSinceSeq(ctx, 0)
	if err != nil {
		t.Fatalf("EventsSinceSeq after retries: %v", err)
	}
	revokedCountAfter := 0
	for _, ev := range eventsAfter {
		if ev.EventType == "contractor.access_revoked" && ev.EntityID == "CO-010" {
			revokedCountAfter++
		}
	}
	if revokedCountAfter != revokedCountBefore {
		t.Fatalf("retries emitted %d extra contractor.access_revoked events", revokedCountAfter-revokedCountBefore)
	}
}

func TestContractorRevokeOnClose_MissingArchiveReZipsInsteadOfDeletingOnlyCopy(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	wipFile := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "only-copy.wav")
	if err := os.MkdirAll(filepath.Dir(wipFile), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(wipFile, []byte("precious"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Simulate an interrupted close: grant revoked, archive_path points to a zip that was lost, worktree still exists.
	if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "system"); err != nil {
		t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
	}
	lostRel := ".office/archives/tickets/CO-010/contractor-CO-010-20261230T120000Z-" + eng.Grant.ID + ".zip"
	if err := st.RecordContractorArchivePath(ctx, "CO-010", []string{eng.Grant.ID}, lostRel); err != nil {
		t.Fatalf("RecordContractorArchivePath: %v", err)
	}

	now = now.Add(5 * time.Second)
	res, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose: %v", err)
	}
	if !res.WorktreeRemoved {
		t.Fatalf("expected worktree to be removed")
	}
	if _, err := os.Stat(res.ArchivePath); err != nil {
		t.Fatalf("returned archive does not exist on disk (%q): %v", res.ArchivePath, err)
	}
	if entries := readZipEntries(t, res.ArchivePath); entries["assets/only-copy.wav"] != "precious" {
		t.Fatalf("re-zipped archive missing only-copy.wav: %+v", entries)
	}
	g, err := st.GetContractorGrant(ctx, eng.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant: %v", err)
	}
	if g.ArchivePath != res.ArchiveRelPath {
		t.Fatalf("grant ArchivePath = %q, want %q", g.ArchivePath, res.ArchiveRelPath)
	}
}

func TestContractorRevokeOnClose_UnrelatedOlderArchiveDoesNotCoverNewLeftoverWorktree(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, _, mgr := setupContractorFixture(t, 50.0, clock)

	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss"); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	firstClose, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose #1: %v", err)
	}

	// Simulate new unarchived files appearing in .worktrees/contractor-CO-010/ after the first close completed.
	strayFile := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "unarchived.wav")
	if err := os.MkdirAll(filepath.Dir(strayFile), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(strayFile, []byte("new-work"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	now = now.Add(10 * time.Second)
	secondClose, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose #2: %v", err)
	}
	if secondClose.ArchiveRelPath == "" || secondClose.ArchiveRelPath == firstClose.ArchiveRelPath {
		t.Fatalf("expected new archive for leftover worktree, got %q (first=%q)", secondClose.ArchiveRelPath, firstClose.ArchiveRelPath)
	}
	if entries := readZipEntries(t, secondClose.ArchivePath); entries["assets/unarchived.wav"] != "new-work" {
		t.Fatalf("new archive missing unarchived.wav: %+v", entries)
	}
}

func TestContractorRevokeOnClose_RecoveredOlderArchiveNotStampedOntoNewerGrant(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	eng1, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage #1: %v", err)
	}
	// Create a grant-tagged archive zip on disk for eng1 without recording it in SQLite.
	archDir := filepath.Join(ws, ".office", "archives", "tickets", "CO-010")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	oldZipName := "contractor-CO-010-20261230T120000Z-" + eng1.Grant.ID + ".zip"
	oldZipAbs := filepath.Join(archDir, oldZipName)
	oldZipRel := ".office/archives/tickets/CO-010/" + oldZipName
	if err := os.WriteFile(oldZipAbs, []byte("fake-zip"), 0o644); err != nil {
		t.Fatalf("WriteFile old zip: %v", err)
	}

	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}

	eng2, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage #2: %v", err)
	}
	// Replace eng2's worktree directory with a regular file so inspect/zip fails.
	wtPath := filepath.Join(ws, ".worktrees", "contractor-CO-010")
	if err := os.RemoveAll(wtPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := os.WriteFile(wtPath, []byte("not-a-dir"), 0o644); err != nil {
		t.Fatalf("WriteFile blocker: %v", err)
	}

	_, err = mgr.RevokeOnClose(ctx, "CO-010")
	if err == nil {
		t.Fatalf("expected RevokeOnClose error when newer grant worktree is invalid")
	}

	g1, err := st.GetContractorGrant(ctx, eng1.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant g1: %v", err)
	}
	if g1.ArchivePath != oldZipRel {
		t.Fatalf("g1 ArchivePath = %q, want %q", g1.ArchivePath, oldZipRel)
	}
	g2, err := st.GetContractorGrant(ctx, eng2.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant g2: %v", err)
	}
	if g2.ArchivePath != "" {
		t.Fatalf("newer grant g2 must NOT inherit older grant archive_path, got %q", g2.ArchivePath)
	}
}

func TestContractorRevokeOnClose_EventIncludesPendingCEOAndRecoveredGrantIDs(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	_, st, mgr := setupContractorFixture(t, 50.0, clock)

	// Request over the Boss cap creates a pending_ceo grant with no worktree_path.
	pending, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 500.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("Engage over cap: err = %v, want ErrCEOApprovalRequired", err)
	}

	res, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose: %v", err)
	}
	if len(res.RevokedGrantIDs) != 1 || res.RevokedGrantIDs[0] != pending.Grant.ID {
		t.Fatalf("RevokedGrantIDs = %v, want [%s]", res.RevokedGrantIDs, pending.Grant.ID)
	}

	var payload struct {
		GrantIDs []string `json:"grant_ids"`
	}
	if err := json.Unmarshal(res.Event.Payload, &payload); err != nil {
		t.Fatalf("Unmarshal event payload: %v", err)
	}
	if len(payload.GrantIDs) != 1 || payload.GrantIDs[0] != pending.Grant.ID {
		t.Fatalf("contractor.access_revoked grant_ids = %v, want [%s]", payload.GrantIDs, pending.Grant.ID)
	}

	g, err := st.GetContractorGrant(ctx, pending.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant: %v", err)
	}
	if g.ArchivePath != "" {
		t.Fatalf("pending_ceo grant must have empty ArchivePath, got %q", g.ArchivePath)
	}
}

func TestContractorRevokeOnClose_RetriesMissingFinalEventAfterArchiveAndDelete(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	// Simulate Step 1 + Step 2 succeeding (revoked, archived, worktree removed),
	// followed by Step 3 failing before contractor.access_revoked was appended.
	if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "system"); err != nil {
		t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
	}
	archRel := ".office/archives/tickets/CO-010/contractor-CO-010-20261230T120000Z-" + eng.Grant.ID + ".zip"
	if err := st.RecordContractorArchivePath(ctx, "CO-010", []string{eng.Grant.ID}, archRel); err != nil {
		t.Fatalf("RecordContractorArchivePath: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(ws, ".worktrees", "contractor-CO-010")); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}

	res, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("retry RevokeOnClose failed: %v", err)
	}
	if res.Event.EventType != "contractor.access_revoked" {
		t.Fatalf("event type = %q, want contractor.access_revoked", res.Event.EventType)
	}
	if res.ArchiveRelPath != archRel {
		t.Fatalf("ArchiveRelPath = %q, want %q", res.ArchiveRelPath, archRel)
	}

	// Once finalized, another retry returns ErrGrantNotFound.
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); !errors.Is(err, ErrGrantNotFound) {
		t.Fatalf("second retry err = %v, want ErrGrantNotFound", err)
	}
}

func TestContractorRevokeOnClose_ActivationOrderApproveAfterExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	// G1 (pending_ceo) is created FIRST at T0.
	pending, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 200.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("Engage pending: err = %v, want ErrCEOApprovalRequired", err)
	}

	// G2 (active) is created LATER at T1 and writes a file.
	now = now.Add(1 * time.Minute)
	g2Res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage g2: %v", err)
	}
	filePath := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "keep.txt")
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filePath, []byte("owned-by-p"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// G2 expires at T2 without closing.
	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}

	// CEO approves G1 at T3 (same contractor -> preserves worktree, G1 is now owner).
	approved, err := mgr.ApprovePendingGrant(ctx, pending.Grant.ID, "ceo")
	if err != nil {
		t.Fatalf("ApprovePendingGrant: %v", err)
	}
	if approved.Grant.ID != pending.Grant.ID {
		t.Fatalf("approved id = %q, want %q", approved.Grant.ID, pending.Grant.ID)
	}

	// G1 expires at T4 without closing, then ticket closes.
	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket #2: %v", err)
	}

	rev, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose: %v", err)
	}
	if !rev.WorktreeRemoved {
		t.Fatalf("expected WorktreeRemoved=true")
	}

	g1, err := st.GetContractorGrant(ctx, pending.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant g1: %v", err)
	}
	g2, err := st.GetContractorGrant(ctx, g2Res.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant g2: %v", err)
	}
	if g1.ArchivePath == "" {
		t.Fatalf("expected approved-after-expiry grant g1 to receive archive_path, got empty (g2=%q)", g2.ArchivePath)
	}
	if g2.ArchivePath != "" {
		t.Fatalf("expected superseded grant g2 to keep empty archive_path, got %q", g2.ArchivePath)
	}
	foundG1 := false
	for _, id := range rev.RevokedGrantIDs {
		if id == g1.ID {
			foundG1 = true
		}
	}
	if !foundG1 {
		t.Fatalf("expected g1 (%s) in RevokedGrantIDs %v", g1.ID, rev.RevokedGrantIDs)
	}
}

func TestContractorRevokeOnClose_PendingGrantDoesNotHideOlderWorktreeOwner(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	g1Res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage g1: %v", err)
	}
	filePath := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "work.txt")
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filePath, []byte("owner-work"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Expire g1 without closing so it still owns the unarchived worktree.
	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}

	// Create a pending_ceo grant g2 (no worktree_path).
	g2Res, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 200.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("Engage pending g2: err = %v, want ErrCEOApprovalRequired", err)
	}

	rev, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose: %v", err)
	}
	if !rev.WorktreeRemoved {
		t.Fatalf("expected WorktreeRemoved=true")
	}

	var payload struct {
		GrantIDs        []string `json:"grant_ids"`
		WorktreeRemoved bool     `json:"worktree_removed"`
	}
	if err := json.Unmarshal(rev.Event.Payload, &payload); err != nil {
		t.Fatalf("Unmarshal payload: %v", err)
	}
	if !payload.WorktreeRemoved {
		t.Fatalf("expected event worktree_removed=true")
	}
	hasG1, hasG2 := false, false
	for _, id := range payload.GrantIDs {
		if id == g1Res.Grant.ID {
			hasG1 = true
		}
		if id == g2Res.Grant.ID {
			hasG2 = true
		}
	}
	if !hasG1 || !hasG2 {
		t.Fatalf("event grant_ids = %v, want both g1=%s and g2=%s", payload.GrantIDs, g1Res.Grant.ID, g2Res.Grant.ID)
	}

	g1, err := st.GetContractorGrant(ctx, g1Res.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant g1: %v", err)
	}
	g2, err := st.GetContractorGrant(ctx, g2Res.Grant.ID)
	if err != nil {
		t.Fatalf("GetContractorGrant g2: %v", err)
	}
	if g1.ArchivePath == "" {
		t.Fatalf("expected g1 archive_path to be populated")
	}
	if g2.ArchivePath != "" {
		t.Fatalf("expected pending g2 archive_path to remain empty, got %q", g2.ArchivePath)
	}

	// Second close must return ErrGrantNotFound (no duplicate event).
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); !errors.Is(err, ErrGrantNotFound) {
		t.Fatalf("second RevokeOnClose err = %v, want ErrGrantNotFound", err)
	}
}

func TestContractorRevokeOnClose_ReturnsCleanupErrBeforeNotFound(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss"); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}

	wtPath := filepath.Join(ws, ".worktrees", "contractor-CO-010")
	if err := os.RemoveAll(wtPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := os.WriteFile(wtPath, []byte("not-a-dir"), 0o644); err != nil {
		t.Fatalf("WriteFile blocker: %v", err)
	}

	_, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err == nil {
		t.Fatalf("expected error for non-directory worktree")
	}
	if errors.Is(err, ErrGrantNotFound) {
		t.Fatalf("expected inspection/cleanup error, got ErrGrantNotFound: %v", err)
	}
}

func TestContractorRevokeOnClose_RecoveredEventPreservesWorktreeRemovedAndProtectsNewLeftover(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	wtDir := filepath.Join(ws, ".worktrees", "contractor-CO-010")
	if err := os.MkdirAll(filepath.Join(wtDir, "assets"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "assets", "old.txt"), []byte("old-content"), 0o644); err != nil {
		t.Fatalf("WriteFile old.txt: %v", err)
	}

	// Simulate Step 1 (revoke) + Step 2a (zip + record archive_path) + Step 2b (remove + record worktree_removed)
	// before Step 3 (contractor.access_revoked) fails.
	if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "system"); err != nil {
		t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
	}
	oldArchName := "contractor-CO-010-20261230T120000Z-" + eng.Grant.ID + ".zip"
	_, oldArchRel, err := archiveWorktreeToZip(ws, "CO-010", oldArchName)
	if err != nil {
		t.Fatalf("archiveWorktreeToZip: %v", err)
	}
	if err := st.RecordContractorArchivePath(ctx, "CO-010", []string{eng.Grant.ID}, oldArchRel); err != nil {
		t.Fatalf("RecordContractorArchivePath: %v", err)
	}
	if err := os.RemoveAll(wtDir); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := st.RecordContractorWorktreeRemoved(ctx, "CO-010", []string{eng.Grant.ID}, oldArchRel, "system"); err != nil {
		t.Fatalf("RecordContractorWorktreeRemoved: %v", err)
	}

	// Retry recovers missing final event and MUST preserve worktree_removed: true.
	res1, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("retry RevokeOnClose: %v", err)
	}
	if !res1.WorktreeRemoved {
		t.Fatalf("recovered RevokeOnClose WorktreeRemoved = false, want true")
	}
	var payload struct {
		WorktreeRemoved bool `json:"worktree_removed"`
	}
	if err := json.Unmarshal(res1.Event.Payload, &payload); err != nil {
		t.Fatalf("Unmarshal payload: %v", err)
	}
	if !payload.WorktreeRemoved {
		t.Fatalf("recovered event worktree_removed = false, want true")
	}

	// Now a brand-new leftover folder appears at the same path while old zip still exists.
	if err := os.MkdirAll(filepath.Join(wtDir, "assets"), 0o755); err != nil {
		t.Fatalf("MkdirAll new leftover: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "assets", "new.txt"), []byte("new-content"), 0o644); err != nil {
		t.Fatalf("WriteFile new.txt: %v", err)
	}

	res2, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("leftover RevokeOnClose: %v", err)
	}
	if res2.ArchiveRelPath == "" || res2.ArchiveRelPath == oldArchRel {
		t.Fatalf("new leftover MUST be zipped into a new archive, got %q (old=%q)", res2.ArchiveRelPath, oldArchRel)
	}
	if !archiveContainsFile(t, res2.ArchivePath, "assets/new.txt") {
		t.Fatalf("new leftover archive %s missing assets/new.txt", res2.ArchivePath)
	}
	if !archiveContainsFile(t, filepath.Join(ws, filepath.FromSlash(oldArchRel)), "assets/old.txt") {
		t.Fatalf("old archive %s lost assets/old.txt", oldArchRel)
	}
}

func TestContractorRevokeOnClose_LeftoverArchivesDoNotOverwriteSameSecond(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, _, mgr := setupContractorFixture(t, 50.0, clock)

	// Engage and cleanly close a grant so CO-010 has grant history on the ticket.
	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss"); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); err != nil {
		t.Fatalf("initial RevokeOnClose: %v", err)
	}

	wtDir := filepath.Join(ws, ".worktrees", "contractor-CO-010")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "first.txt"), []byte("one"), 0o644); err != nil {
		t.Fatalf("WriteFile first.txt: %v", err)
	}
	res1, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose #1: %v", err)
	}

	// Same exact timestamp (frozen clock).
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatalf("MkdirAll #2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "second.txt"), []byte("two"), 0o644); err != nil {
		t.Fatalf("WriteFile second.txt: %v", err)
	}
	res2, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("RevokeOnClose #2: %v", err)
	}

	if res1.ArchivePath == res2.ArchivePath {
		t.Fatalf("leftover archive collision: both wrote %q", res1.ArchivePath)
	}
	if !archiveContainsFile(t, res1.ArchivePath, "first.txt") {
		t.Fatalf("first leftover archive %s missing first.txt (was overwritten?)", res1.ArchivePath)
	}
	if !archiveContainsFile(t, res2.ArchivePath, "second.txt") {
		t.Fatalf("second leftover archive %s missing second.txt", res2.ArchivePath)
	}
}

func TestContractorEngage_DoesNotLeakExpiredWorktreeToDifferentContractor(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID:         "design-contractor",
		Role:       "design-specialist",
		Department: "Media",
		Kind:       "contractor",
		Model:      "gemini-4-hydrogen-medium",
		Status:     "idle",
	}, "ceo"); err != nil {
		t.Fatalf("UpsertSeat design-contractor: %v", err)
	}

	// Contractor A creates worktree and leaves unarchived files when grant expires.
	if _, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss"); err != nil {
		t.Fatalf("Engage A: %v", err)
	}
	secretPath := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "secret-a.txt")
	if err := os.MkdirAll(filepath.Dir(secretPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(secretPath, []byte("contractor-a-only"), 0o644); err != nil {
		t.Fatalf("WriteFile secret-a.txt: %v", err)
	}

	now = now.Add(3 * time.Hour)
	if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
		t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
	}

	// Contractor B must NOT inherit Contractor A's unarchived files via Engage.
	if _, err := mgr.Engage(ctx, "design-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss"); err == nil {
		t.Fatalf("expected Engage for different contractor B to fail when A's unarchived worktree exists")
	}
	if _, err := os.Stat(secretPath); err != nil {
		t.Fatalf("Contractor A's file must remain intact for RevokeOnClose, got stat err: %v", err)
	}

	// Contractor B must also NOT inherit Contractor A's unarchived files via ApprovePendingGrant.
	pendingB, err := mgr.Engage(ctx, "design-contractor", "CO-010", []string{"assets/**"}, 200.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("Engage pending B: err = %v, want ErrCEOApprovalRequired", err)
	}
	if _, err := mgr.ApprovePendingGrant(ctx, pendingB.Grant.ID, "ceo"); err == nil {
		t.Fatalf("expected ApprovePendingGrant for different contractor B to fail when A's unarchived worktree exists")
	}
	if _, err := os.Stat(secretPath); err != nil {
		t.Fatalf("Contractor A's file must remain intact after rejected approval for B, got stat err: %v", err)
	}
}

func TestContractorRevokeOnClose_CleanupErrorEventPreservesWorktreeRemovedAndProtectsNewFiles(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	t.Run("missing_worktree_retry_preserves_removed_true", func(t *testing.T) {
		ws, st, mgr := setupContractorFixture(t, 50.0, clock)
		eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
		if err != nil {
			t.Fatalf("Engage: %v", err)
		}
		wtDir := filepath.Join(ws, ".worktrees", "contractor-CO-010")
		if err := os.MkdirAll(filepath.Join(wtDir, "assets"), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, "assets", "old.txt"), []byte("old-content"), 0o644); err != nil {
			t.Fatalf("WriteFile old.txt: %v", err)
		}
		if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "system"); err != nil {
			t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
		}
		oldArchName := "contractor-CO-010-20261230T120000Z-" + eng.Grant.ID + ".zip"
		_, oldArchRel, err := archiveWorktreeToZip(ws, "CO-010", oldArchName)
		if err != nil {
			t.Fatalf("archiveWorktreeToZip: %v", err)
		}
		if err := st.RecordContractorArchivePath(ctx, "CO-010", []string{eng.Grant.ID}, oldArchRel); err != nil {
			t.Fatalf("RecordContractorArchivePath: %v", err)
		}
		if err := os.RemoveAll(wtDir); err != nil {
			t.Fatalf("RemoveAll: %v", err)
		}
		// Simulate RecordContractorWorktreeRemoved failing after deletion, leaving
		// only a contractor.access_revoked event with worktree_removed=true and cleanup_error.
		if _, err := st.FinalizeContractorRevocationWithEvent(
			ctx, "CO-010", []string{eng.Grant.ID}, []string{eng.Grant.ID}, []string{"audio-contractor"},
			oldArchRel, true, "injected RecordContractorWorktreeRemoved failure", "system",
		); err != nil {
			t.Fatalf("FinalizeContractorRevocationWithEvent: %v", err)
		}

		res, err := mgr.RevokeOnClose(ctx, "CO-010")
		if err != nil {
			t.Fatalf("retry RevokeOnClose: %v", err)
		}
		if !res.WorktreeRemoved {
			t.Fatalf("retry WorktreeRemoved = false, want true")
		}
		var payload struct {
			WorktreeRemoved bool   `json:"worktree_removed"`
			CleanupError    string `json:"cleanup_error"`
		}
		if err := json.Unmarshal(res.Event.Payload, &payload); err != nil {
			t.Fatalf("Unmarshal payload: %v", err)
		}
		if !payload.WorktreeRemoved || payload.CleanupError != "" {
			t.Fatalf("retry event payload = %+v, want worktree_removed=true and empty cleanup_error", payload)
		}
	})

	t.Run("new_files_after_cleanup_error_get_fresh_archive", func(t *testing.T) {
		ws, st, mgr := setupContractorFixture(t, 50.0, clock)
		eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
		if err != nil {
			t.Fatalf("Engage: %v", err)
		}
		wtDir := filepath.Join(ws, ".worktrees", "contractor-CO-010")
		if err := os.MkdirAll(filepath.Join(wtDir, "assets"), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, "assets", "old.txt"), []byte("old-content"), 0o644); err != nil {
			t.Fatalf("WriteFile old.txt: %v", err)
		}
		if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "system"); err != nil {
			t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
		}
		oldArchName := "contractor-CO-010-20261230T120000Z-" + eng.Grant.ID + ".zip"
		_, oldArchRel, err := archiveWorktreeToZip(ws, "CO-010", oldArchName)
		if err != nil {
			t.Fatalf("archiveWorktreeToZip: %v", err)
		}
		if err := st.RecordContractorArchivePath(ctx, "CO-010", []string{eng.Grant.ID}, oldArchRel); err != nil {
			t.Fatalf("RecordContractorArchivePath: %v", err)
		}
		if err := os.RemoveAll(wtDir); err != nil {
			t.Fatalf("RemoveAll: %v", err)
		}
		if _, err := st.FinalizeContractorRevocationWithEvent(
			ctx, "CO-010", []string{eng.Grant.ID}, []string{eng.Grant.ID}, []string{"audio-contractor"},
			oldArchRel, true, "injected RecordContractorWorktreeRemoved failure", "system",
		); err != nil {
			t.Fatalf("FinalizeContractorRevocationWithEvent: %v", err)
		}

		// New files appear at the worktree path before retry.
		if err := os.MkdirAll(filepath.Join(wtDir, "assets"), 0o755); err != nil {
			t.Fatalf("MkdirAll new: %v", err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, "assets", "new.txt"), []byte("new-content"), 0o644); err != nil {
			t.Fatalf("WriteFile new.txt: %v", err)
		}

		res, err := mgr.RevokeOnClose(ctx, "CO-010")
		if err != nil {
			t.Fatalf("retry RevokeOnClose: %v", err)
		}
		if res.ArchiveRelPath == "" || res.ArchiveRelPath == oldArchRel {
			t.Fatalf("expected fresh archive for new files, got %q (old=%q)", res.ArchiveRelPath, oldArchRel)
		}
		if !archiveContainsFile(t, res.ArchivePath, "assets/new.txt") {
			t.Fatalf("new archive %s missing assets/new.txt", res.ArchivePath)
		}
		if !archiveContainsFile(t, filepath.Join(ws, filepath.FromSlash(oldArchRel)), "assets/old.txt") {
			t.Fatalf("old archive %s lost assets/old.txt", oldArchRel)
		}
	})
}

func TestContractorRevokeOnClose_PendingOnlyRetryAndExcludesSetupFailedRollback(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ws, st, mgr := setupContractorFixture(t, 50.0, clock)

	// Create a grant rolled back by worktree_setup_failed — must NOT be recovered by close retry.
	setupFailed, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 10.0, "boss")
	if err != nil {
		t.Fatalf("Engage setupFailed: %v", err)
	}
	if err := st.RevokeContractorGrantByID(ctx, setupFailed.Grant.ID, "system", "worktree_setup_failed"); err != nil {
		t.Fatalf("RevokeContractorGrantByID: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(ws, ".worktrees", "contractor-CO-010")); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if _, err := mgr.RevokeOnClose(ctx, "CO-010"); !errors.Is(err, ErrGrantNotFound) {
		t.Fatalf("RevokeOnClose with only worktree_setup_failed grant = %v, want ErrGrantNotFound", err)
	}

	// Now create a pending_ceo grant, revoke step 1 without calling FinalizeContractorRevocationWithEvent.
	pending, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 200.0, "boss")
	if !errors.Is(err, ErrCEOApprovalRequired) {
		t.Fatalf("Engage pending: err = %v, want ErrCEOApprovalRequired", err)
	}
	if _, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "system"); err != nil {
		t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
	}

	res, err := mgr.RevokeOnClose(ctx, "CO-010")
	if err != nil {
		t.Fatalf("retry RevokeOnClose for pending-only grant: %v", err)
	}
	if res.ArchivePath != "" || res.ArchiveRelPath != "" {
		t.Fatalf("pending-only close must have empty archive paths, got abs=%q rel=%q", res.ArchivePath, res.ArchiveRelPath)
	}
	var payload struct {
		GrantIDs    []string `json:"grant_ids"`
		ArchivePath string   `json:"archive_path"`
	}
	if err := json.Unmarshal(res.Event.Payload, &payload); err != nil {
		t.Fatalf("Unmarshal payload: %v", err)
	}
	if !slices.Contains(payload.GrantIDs, pending.Grant.ID) {
		t.Fatalf("event grant_ids %v missing pending grant %q", payload.GrantIDs, pending.Grant.ID)
	}
	if slices.Contains(payload.GrantIDs, setupFailed.Grant.ID) {
		t.Fatalf("event grant_ids %v must not include worktree_setup_failed grant %q", payload.GrantIDs, setupFailed.Grant.ID)
	}
	if payload.ArchivePath != "" {
		t.Fatalf("pending-only event archive_path = %q, want empty", payload.ArchivePath)
	}
}

func TestContractorRevokeOnClose_MissingWorktreeWithoutArchiveFinalizes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	t.Run("expired_owner_missing_wt_no_archive", func(t *testing.T) {
		ws, st, mgr := setupContractorFixture(t, 50.0, clock)
		eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
		if err != nil {
			t.Fatalf("Engage: %v", err)
		}
		if err := os.RemoveAll(filepath.Join(ws, ".worktrees", "contractor-CO-010")); err != nil {
			t.Fatalf("RemoveAll: %v", err)
		}
		now = now.Add(3 * time.Hour)
		if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
			t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
		}

		res, err := mgr.RevokeOnClose(ctx, "CO-010")
		if err != nil {
			t.Fatalf("RevokeOnClose: %v", err)
		}
		if res.ArchivePath != "" || res.ArchiveRelPath != "" {
			t.Fatalf("expected empty archive paths, got abs=%q rel=%q", res.ArchivePath, res.ArchiveRelPath)
		}
		var payload struct {
			GrantIDs    []string `json:"grant_ids"`
			ArchivePath string   `json:"archive_path"`
		}
		if err := json.Unmarshal(res.Event.Payload, &payload); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !slices.Contains(payload.GrantIDs, eng.Grant.ID) {
			t.Fatalf("event grant_ids %v missing expired owner %q", payload.GrantIDs, eng.Grant.ID)
		}
		if payload.ArchivePath != "" {
			t.Fatalf("event archive_path = %q, want empty", payload.ArchivePath)
		}
		got, err := st.GetContractorGrant(ctx, eng.Grant.ID)
		if err != nil {
			t.Fatalf("GetContractorGrant: %v", err)
		}
		if got.ArchivePath != "" {
			t.Fatalf("DB archive_path = %q, want empty when worktree missing", got.ArchivePath)
		}
	})

	t.Run("mixed_expired_owner_missing_wt_and_pending_grant", func(t *testing.T) {
		ws, st, mgr := setupContractorFixture(t, 50.0, clock)
		eng, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 20.0, "boss")
		if err != nil {
			t.Fatalf("Engage: %v", err)
		}
		if err := os.RemoveAll(filepath.Join(ws, ".worktrees", "contractor-CO-010")); err != nil {
			t.Fatalf("RemoveAll: %v", err)
		}
		now = now.Add(3 * time.Hour)
		if _, err := st.ExpireDueContractorGrantsForTicket(ctx, "CO-010", now, "system"); err != nil {
			t.Fatalf("ExpireDueContractorGrantsForTicket: %v", err)
		}
		pending, err := mgr.Engage(ctx, "audio-contractor", "CO-010", []string{"assets/**"}, 200.0, "boss")
		if !errors.Is(err, ErrCEOApprovalRequired) {
			t.Fatalf("Engage pending: err = %v, want ErrCEOApprovalRequired", err)
		}

		res, err := mgr.RevokeOnClose(ctx, "CO-010")
		if err != nil {
			t.Fatalf("RevokeOnClose: %v", err)
		}
		var payload struct {
			GrantIDs []string `json:"grant_ids"`
		}
		if err := json.Unmarshal(res.Event.Payload, &payload); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !slices.Contains(payload.GrantIDs, eng.Grant.ID) || !slices.Contains(payload.GrantIDs, pending.Grant.ID) {
			t.Fatalf("event grant_ids %v must contain both expired owner %q and pending %q", payload.GrantIDs, eng.Grant.ID, pending.Grant.ID)
		}
		if res.ArchivePath != "" || res.ArchiveRelPath != "" {
			t.Fatalf("expected empty archive paths, got abs=%q rel=%q", res.ArchivePath, res.ArchiveRelPath)
		}
	})
}

func archiveContainsFile(t *testing.T, zipPath, wantName string) bool {
	t.Helper()
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("zip.OpenReader(%q): %v", zipPath, err)
	}
	defer func() { _ = r.Close() }()
	for _, f := range r.File {
		if f.Name == wantName {
			return true
		}
	}
	return false
}
