package store

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

func TestContractorGrantsMigrationAndLifecycle(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	// Migration 002 must create contractor_grants and bump schema version to >= 2.
	ver, err := st.SchemaVersion(ctx)
	if err != nil || ver < 2 {
		t.Fatalf("SchemaVersion = (%d, %v), want >= 2", ver, err)
	}
	var tbl string
	if err := st.readDB.QueryRowContext(
		ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'contractor_grants'`,
	).Scan(&tbl); err != nil || tbl != "contractor_grants" {
		t.Fatalf("contractor_grants table lookup = (%q, %v), want contractor_grants", tbl, err)
	}

	// Setup seats and ticket.
	if _, err := st.UpsertSeat(ctx, Seat{
		ID:             "boss",
		Role:           "boss",
		Department:     "Executive",
		Kind:           "permanent",
		Status:         "working",
		ConversationID: "conv-boss",
	}, "ceo"); err != nil {
		t.Fatalf("UpsertSeat(boss): %v", err)
	}
	if _, err := st.UpsertSeat(ctx, Seat{
		ID:             "audio-1",
		Role:           "audio-specialist",
		Department:     "Media",
		Kind:           "contractor",
		Model:          "gemini-4-hydrogen-medium",
		Status:         "idle",
		ConversationID: "conv-audio-profile",
	}, "boss"); err != nil {
		t.Fatalf("UpsertSeat(audio-1): %v", err)
	}
	if _, err := st.UpsertSeat(ctx, Seat{
		ID:     "backend-lead",
		Role:   "lead",
		Kind:   "permanent",
		Status: "working",
	}, "boss"); err != nil {
		t.Fatalf("UpsertSeat(backend-lead): %v", err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{
		ID:    "CO-010",
		Title: "Audio pack",
	}, "boss"); err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	expires := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Microsecond)

	// Permanent staff seats cannot receive contractor grants.
	if _, err := st.CreateContractorGrant(ctx, ContractorGrant{
		ID:               "cg-perm",
		ContractorID:     "backend-lead",
		TicketID:         "CO-010",
		TokenHash:        "hash-perm",
		ScopeGlobs:       []string{"assets/**"},
		BudgetCeilingUSD: 10,
		ApprovedBy:       "boss",
		Status:           ContractorGrantActive,
		WorktreePath:     ".worktrees/contractor-CO-010",
		ExpiresAt:        expires,
	}, "boss"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("permanent seat grant err = %v, want ErrInvalidInput", err)
	}

	// Invalid budget (negative / NaN) rejected.
	if _, err := st.CreateContractorGrant(ctx, ContractorGrant{
		ID:               "cg-neg",
		ContractorID:     "audio-1",
		TicketID:         "CO-010",
		TokenHash:        "hash-neg",
		ScopeGlobs:       []string{"assets/**"},
		BudgetCeilingUSD: -1,
		ApprovedBy:       "boss",
		Status:           ContractorGrantActive,
		WorktreePath:     ".worktrees/contractor-CO-010",
		ExpiresAt:        expires,
	}, "boss"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative budget grant err = %v, want ErrInvalidInput", err)
	}
	if _, err := st.CreateContractorGrant(ctx, ContractorGrant{
		ID:               "cg-nan",
		ContractorID:     "audio-1",
		TicketID:         "CO-010",
		TokenHash:        "hash-nan",
		ScopeGlobs:       []string{"assets/**"},
		BudgetCeilingUSD: math.NaN(),
		ApprovedBy:       "boss",
		Status:           ContractorGrantActive,
		WorktreePath:     ".worktrees/contractor-CO-010",
		ExpiresAt:        expires,
	}, "boss"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("NaN budget grant err = %v, want ErrInvalidInput", err)
	}

	// Create active contractor grant.
	ev, err := st.CreateContractorGrant(ctx, ContractorGrant{
		ID:               "cg-1",
		ContractorID:     "audio-1",
		TicketID:         "CO-010",
		TokenHash:        "hash-1",
		ScopeGlobs:       []string{"assets/audio/**", "README.md"},
		BudgetCeilingUSD: 25.5,
		ApprovedBy:       "boss",
		Status:           ContractorGrantActive,
		WorktreePath:     ".worktrees/contractor-CO-010",
		ExpiresAt:        expires,
	}, "boss")
	if err != nil {
		t.Fatalf("CreateContractorGrant: %v", err)
	}
	if ev.EventType != "contractor.engaged" || ev.EntityID != "cg-1" {
		t.Fatalf("event = (%q, %q), want (contractor.engaged, cg-1)", ev.EventType, ev.EntityID)
	}

	// Contractor seat is now working on CO-010 while profile info is preserved.
	seat, err := st.GetSeat(ctx, "audio-1")
	if err != nil {
		t.Fatalf("GetSeat: %v", err)
	}
	if seat.Status != "working" || seat.ActiveTicketID != "CO-010" || seat.Role != "audio-specialist" || seat.ConversationID != "conv-audio-profile" {
		t.Fatalf("seat after engage = %+v", seat)
	}

	// Lookups work by ID, token hash, and active ticket.
	byID, err := st.GetContractorGrant(ctx, "cg-1")
	if err != nil {
		t.Fatalf("GetContractorGrant: %v", err)
	}
	if byID.ContractorID != "audio-1" || byID.TicketID != "CO-010" || len(byID.ScopeGlobs) != 2 || byID.BudgetCeilingUSD != 25.5 {
		t.Fatalf("byID = %+v", byID)
	}
	byHash, err := st.GetContractorGrantByTokenHash(ctx, "hash-1")
	if err != nil || byHash.ID != "cg-1" {
		t.Fatalf("GetContractorGrantByTokenHash = (%+v, %v), want cg-1", byHash, err)
	}
	byTicket, err := st.GetActiveContractorGrantByTicket(ctx, "CO-010")
	if err != nil || byTicket.ID != "cg-1" {
		t.Fatalf("GetActiveContractorGrantByTicket = (%+v, %v), want cg-1", byTicket, err)
	}

	// Second active grant on the same ticket is rejected by the partial unique index.
	if _, err := st.CreateContractorGrant(ctx, ContractorGrant{
		ID:               "cg-dup",
		ContractorID:     "audio-1",
		TicketID:         "CO-010",
		TokenHash:        "hash-dup",
		ScopeGlobs:       []string{"assets/**"},
		BudgetCeilingUSD: 10,
		ApprovedBy:       "boss",
		Status:           ContractorGrantActive,
		WorktreePath:     ".worktrees/contractor-CO-010",
		ExpiresAt:        expires,
	}, "boss"); err == nil {
		t.Fatalf("expected duplicate active grant on same ticket to fail")
	}

	// Revoke grants for ticket resets seat to idle while keeping profile fields.
	revoked, err := st.RevokeContractorGrantsForTicket(ctx, "CO-010", "boss")
	if err != nil {
		t.Fatalf("RevokeContractorGrantsForTicket: %v", err)
	}
	if len(revoked) != 1 || revoked[0].ID != "cg-1" || revoked[0].Status != ContractorGrantRevoked || revoked[0].RevokedAt == nil {
		t.Fatalf("revoked = %+v", revoked)
	}

	seatAfter, err := st.GetSeat(ctx, "audio-1")
	if err != nil {
		t.Fatalf("GetSeat after revoke: %v", err)
	}
	if seatAfter.Status != "idle" || seatAfter.ActiveTicketID != "" || seatAfter.Role != "audio-specialist" || seatAfter.ConversationID != "conv-audio-profile" {
		t.Fatalf("seat after revoke = %+v", seatAfter)
	}

	// Active lookup now returns ErrNotFound.
	if _, err := st.GetActiveContractorGrantByTicket(ctx, "CO-010"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetActiveContractorGrantByTicket after revoke = %v, want ErrNotFound", err)
	}

	// Finalize records archive_path and appends contractor.access_revoked.
	evRev, err := st.FinalizeContractorRevocation(ctx, "CO-010", []string{"cg-1"}, []string{"audio-1"}, ".office/archives/tickets/CO-010/cg-1.zip", true, "", "boss")
	if err != nil {
		t.Fatalf("FinalizeContractorRevocation: %v", err)
	}
	if evRev.EventType != "contractor.access_revoked" || evRev.EntityID != "CO-010" {
		t.Fatalf("finalize event = (%q, %q), want (contractor.access_revoked, CO-010)", evRev.EventType, evRev.EntityID)
	}
	storedRev, err := st.GetContractorGrant(ctx, "cg-1")
	if err != nil {
		t.Fatalf("GetContractorGrant after finalize: %v", err)
	}
	if storedRev.ArchivePath != ".office/archives/tickets/CO-010/cg-1.zip" {
		t.Fatalf("ArchivePath = %q, want archive zip path", storedRev.ArchivePath)
	}
}

func TestPendingCEOContractorGrantAndApproval(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	if _, err := st.UpsertSeat(ctx, Seat{ID: "boss", Role: "boss", Kind: "permanent"}, "ceo"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertSeat(ctx, Seat{ID: "audio-1", Role: "audio", Kind: "contractor", Status: "idle"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-011", Title: "Big audio job"}, "boss"); err != nil {
		t.Fatal(err)
	}

	ev, err := st.CreatePendingContractorGrantWithKnock(ctx, ContractorGrant{
		ID:               "cg-pending",
		ContractorID:     "audio-1",
		TicketID:         "CO-011",
		ScopeGlobs:       []string{"assets/**"},
		BudgetCeilingUSD: 250,
		ApprovedBy:       "boss",
		Status:           ContractorGrantPendingCEO,
	}, Knock{
		ID:       "knock-cg-1",
		SeatID:   "boss",
		Category: "blocked_on_ceo",
		Summary:  "Contractor audio-1 exceeds Boss budget cap",
		TicketID: "CO-011",
	}, "boss")
	if err != nil {
		t.Fatalf("CreatePendingContractorGrantWithKnock: %v", err)
	}
	if ev.EventType != "contractor.approval_requested" {
		t.Fatalf("event type = %q, want contractor.approval_requested", ev.EventType)
	}

	knock, err := st.GetKnock(ctx, "knock-cg-1")
	if err != nil || knock.Status != "pending" || knock.Category != "blocked_on_ceo" {
		t.Fatalf("knock = (%+v, %v)", knock, err)
	}
	seat, err := st.GetSeat(ctx, "audio-1")
	if err != nil || seat.Status != "idle" || seat.ActiveTicketID != "" {
		t.Fatalf("seat should remain idle while pending CEO: %+v, err=%v", seat, err)
	}

	// Non-CEO cannot activate a pending grant.
	exp := time.Now().UTC().Add(time.Hour)
	if _, _, err := st.ActivatePendingContractorGrant(ctx, "cg-pending", "hash-approved", ".worktrees/contractor-CO-011", exp, "boss"); !errors.Is(err, ErrCEOOnly) {
		t.Fatalf("non-CEO ActivatePendingContractorGrant err = %v, want ErrCEOOnly", err)
	}

	// CEO activates pending grant and resolves knock atomically.
	activated, evAct, err := st.ActivatePendingContractorGrant(ctx, "cg-pending", "hash-approved", ".worktrees/contractor-CO-011", exp, "ceo")
	if err != nil {
		t.Fatalf("CEO ActivatePendingContractorGrant: %v", err)
	}
	if activated.Status != ContractorGrantActive || activated.ApprovedBy != "ceo" || evAct.EventType != "contractor.engaged" {
		t.Fatalf("activated = (%+v, %q)", activated, evAct.EventType)
	}
	resolvedKnock, err := st.GetKnock(ctx, "knock-cg-1")
	if err != nil || resolvedKnock.Status != "waved_in" || resolvedKnock.ResolvedBy != "ceo" {
		t.Fatalf("resolvedKnock = (%+v, %v)", resolvedKnock, err)
	}
	seatActive, err := st.GetSeat(ctx, "audio-1")
	if err != nil || seatActive.Status != "working" || seatActive.ActiveTicketID != "CO-011" {
		t.Fatalf("seatActive = (%+v, %v)", seatActive, err)
	}
}
