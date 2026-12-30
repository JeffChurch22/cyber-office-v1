package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), ".office", "office.db")
	st, err := Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close(): %v", err)
		}
	})
	return st, dbPath
}

func TestOpenInitializesPragmasAndCoreTables(t *testing.T) {
	ctx := context.Background()
	st, dbPath := openTestStore(t)

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected database file at %q: %v", dbPath, err)
	}

	// Verify WAL journal mode, foreign_keys = ON, and busy_timeout > 0.
	var journalMode string
	if err := st.writeDB.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want %q", journalMode, "wal")
	}

	var fk int
	if err := st.writeDB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}

	var busyTimeout int
	if err := st.writeDB.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if busyTimeout < 5000 {
		t.Fatalf("busy_timeout = %d, want >= 5000", busyTimeout)
	}

	wantTables := []string{
		"seats",
		"tickets",
		"board_cards",
		"events",
		"knocks",
		"knock_ledgers",
		"handoffs",
		"handoff_merge_claims",
		"qa_verdicts",
		"ceo_overrides",
		"audits",
		"successions",
		"ceo_state",
		"schema_migrations",
	}
	for _, tbl := range wantTables {
		var name string
		err := st.readDB.QueryRowContext(
			ctx,
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`,
			tbl,
		).Scan(&name)
		if err != nil {
			t.Fatalf("expected table %q to exist: %v", tbl, err)
		}
	}

	ceoState, err := st.GetCEOState(ctx)
	if err != nil {
		t.Fatalf("GetCEOState: %v", err)
	}
	if !ceoState.DoorOpen {
		t.Fatalf("default DoorOpen = false, want true")
	}
}

func TestMigrationsAreRepeatableAndPreserveData(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), ".office", "office.db")

	st1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	ver1, err := st1.SchemaVersion(ctx)
	if err != nil || ver1 < 1 {
		t.Fatalf("SchemaVersion = (%d, %v), want >= 1", ver1, err)
	}

	// Re-running Migrate on the same open handle must be a clean no-op.
	if err := st1.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate on open handle: %v", err)
	}

	if _, err := st1.UpsertSeat(ctx, Seat{
		ID:         "backend-lead",
		Role:       "Backend Lead",
		Department: "Governance & State",
		Kind:       "permanent",
		Model:      "gemini-4-neon-high",
		Status:     "working",
	}, "boss"); err != nil {
		t.Fatalf("UpsertSeat: %v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("Close first handle: %v", err)
	}

	// Re-opening the same DB runs migrations again and must keep existing rows.
	st2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer st2.Close()

	ver2, err := st2.SchemaVersion(ctx)
	if err != nil || ver2 != ver1 {
		t.Fatalf("SchemaVersion after reopen = (%d, %v), want %d", ver2, err, ver1)
	}

	seat, err := st2.GetSeat(ctx, "backend-lead")
	if err != nil {
		t.Fatalf("GetSeat after reopen: %v", err)
	}
	if seat.Role != "Backend Lead" {
		t.Fatalf("seat.Role = %q, want %q", seat.Role, "Backend Lead")
	}
}

func TestEveryDomainWriteAppendsSameTransactionEvent(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	// 1. Seat
	evSeat, err := st.UpsertSeat(ctx, Seat{
		ID:             "backend-lead",
		Role:           "Backend Lead",
		Department:     "Governance & State",
		Kind:           "permanent",
		Model:          "gemini-4-neon-high",
		Status:         "working",
		DeskPath:       ".office/desks/backend-lead",
		ConversationID: "conv-1",
	}, "boss")
	if err != nil {
		t.Fatalf("UpsertSeat: %v", err)
	}

	// 2. Ticket create + status update
	evTicketCreate, err := st.CreateTicket(ctx, Ticket{
		ID:            "CO-007",
		Title:         "Add SQLite State Database",
		Milestone:     "M1",
		Department:    "Governance & State",
		Status:        "In Progress",
		Priority:      "P0",
		FastLaneClass: "Architectural",
		OwnerSeatID:   "backend-lead",
		OwnerRole:     "Backend Lead",
		AgyModel:      "gemini-4-carbon-high",
		EstimatePts:   5,
	}, "boss")
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	evTicketStatus, err := st.UpdateTicketStatus(ctx, "CO-007", "Handoff Tray", "backend-lead")
	if err != nil {
		t.Fatalf("UpdateTicketStatus: %v", err)
	}

	// 3. Board card
	evCard, err := st.UpsertBoardCard(ctx, BoardCard{
		ID:         "card-CO-007",
		TicketID:   "CO-007",
		ColumnName: "Handoff Tray",
		Department: "Governance & State",
		OwnerBadge: "backend-lead",
		AlertState: "normal",
		Position:   1,
	}, "boss")
	if err != nil {
		t.Fatalf("UpsertBoardCard: %v", err)
	}

	// 4. Knock + knock ledger + resolve knock
	evLedger, err := st.UpsertKnockLedger(ctx, KnockLedger{
		SeatID:          "backend-lead",
		Balance:         3,
		Debt:            0,
		BouncedAttempts: 0,
		LastRefillAt:    time.Now().UTC(),
	}, "boss")
	if err != nil {
		t.Fatalf("UpsertKnockLedger: %v", err)
	}

	evKnockCreate, err := st.CreateKnock(ctx, Knock{
		ID:       "knock-1",
		SeatID:   "backend-lead",
		Category: "normal",
		Summary:  "Need CEO sign-off on schema",
		TicketID: "CO-007",
		Cost:     1,
	}, "backend-lead")
	if err != nil {
		t.Fatalf("CreateKnock: %v", err)
	}

	evKnockResolve, err := st.ResolveKnock(ctx, "knock-1", "waved_in", "Approved", "ceo")
	if err != nil {
		t.Fatalf("ResolveKnock: %v", err)
	}

	// 5. Handoff + status update
	evHandoff, err := st.CreateHandoff(ctx, Handoff{
		ID:                  "handoff-1",
		TicketID:            "CO-007",
		SeatID:              "backend-lead",
		BaseGitSHA:          "abc111",
		HeadSHA:             "def222",
		SpecVersion:         "v1",
		QACheckCmd:          "go test -race ./internal/store/...",
		StagedArtifactOrURL: ".office/handoff/CO-007/handoff.yaml",
		DiffStat:            "4 files changed",
		HandoffPath:         ".office/handoff/CO-007/handoff.yaml",
	}, "backend-lead")
	if err != nil {
		t.Fatalf("CreateHandoff: %v", err)
	}

	evHandoffStatus, err := st.UpdateHandoffStatus(ctx, "handoff-1", "qa_passed", "qa-verifier")
	if err != nil {
		t.Fatalf("UpdateHandoffStatus: %v", err)
	}

	// 6. QA Verdict
	evQA, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID:             "qa-1",
		HandoffID:      "handoff-1",
		TicketID:       "CO-007",
		HeadSHA:        "def222",
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "All tests green",
		EvidenceJSON:   json.RawMessage(`{"tests_passed":true}`),
	}, "qa-verifier")
	if err != nil {
		t.Fatalf("RecordQAVerdict: %v", err)
	}

	// 7. CEO Override (non-CEO rejected, CEO accepted)
	_, err = st.RecordCEOOverride(ctx, CEOOverride{
		ID:        "ovr-bad",
		TicketID:  "CO-007",
		HandoffID: "handoff-1",
		HeadSHA:   "def222",
		Actor:     "boss",
		Reason:    "not allowed",
	}, "boss")
	if !errors.Is(err, ErrCEOOnly) {
		t.Fatalf("non-CEO RecordCEOOverride err = %v, want ErrCEOOnly", err)
	}

	evOverride, err := st.RecordCEOOverride(ctx, CEOOverride{
		ID:        "ovr-1",
		TicketID:  "CO-007",
		HandoffID: "handoff-1",
		HeadSHA:   "def222",
		Actor:     "ceo",
		Reason:    "Emergency release approved",
	}, "ceo")
	if err != nil {
		t.Fatalf("RecordCEOOverride: %v", err)
	}

	// 8. Audit
	evAudit, err := st.CreateAudit(ctx, Audit{
		ID:                      "audit-1",
		TriggerKind:             "summoned",
		Stage:                   "fresh_eyes",
		TargetSeatID:            "backend-lead",
		AuditorRole:             "fresh_eyes",
		ReportHash:              "sha256:deadbeef",
		Recommendation:          "keep",
		SuggestedSuccessionMode: "",
		ReportJSON:              json.RawMessage(`{"findings":["clean"]}`),
		DissentJSON:             json.RawMessage(`[]`),
	}, "outside-audit-fresh")
	if err != nil {
		t.Fatalf("CreateAudit: %v", err)
	}

	// 9. Succession (non-CEO rejected, CEO accepted)
	_, err = st.RecordSuccession(ctx, Succession{
		ID:         "succ-bad",
		SeatID:     "backend-lead",
		Mode:       "archive",
		DecisionBy: "boss",
	}, "boss")
	if !errors.Is(err, ErrCEOOnly) {
		t.Fatalf("non-CEO RecordSuccession err = %v, want ErrCEOOnly", err)
	}

	evSuccession, err := st.RecordSuccession(ctx, Succession{
		ID:                  "succ-1",
		SeatID:              "backend-lead",
		Mode:                "selective",
		DecisionBy:          "ceo",
		OldConversationID:   "conv-1",
		NewConversationID:   "conv-2",
		ArchivePath:         ".office/archives/desks/backend-lead-20261224",
		SelectedFoldersJSON: json.RawMessage(`["references"]`),
		HandoverNote:        "Keep SQLite docs",
	}, "ceo")
	if err != nil {
		t.Fatalf("RecordSuccession: %v", err)
	}

	// 10. CEO State
	presenceAt := time.Date(2026, 12, 24, 21, 0, 0, 0, time.UTC)
	evCEOState, err := st.UpdateCEOState(ctx, false, presenceAt, "ceo")
	if err != nil {
		t.Fatalf("UpdateCEOState: %v", err)
	}

	// Verify sequence numbers strictly increase and every event has valid JSON payload.
	wantSeqs := []Event{
		evSeat, evTicketCreate, evTicketStatus, evCard,
		evLedger, evKnockCreate, evKnockResolve,
		evHandoff, evHandoffStatus, evQA, evOverride,
		evAudit, evSuccession, evCEOState,
	}
	for i, ev := range wantSeqs {
		wantSeq := int64(i + 1)
		if ev.Seq != wantSeq {
			t.Fatalf("event[%d] (%s) seq = %d, want %d", i, ev.EventType, ev.Seq, wantSeq)
		}
		if !json.Valid(ev.Payload) {
			t.Fatalf("event[%d] (%s) payload is not valid JSON: %s", i, ev.EventType, string(ev.Payload))
		}
		if ev.Actor == "" {
			t.Fatalf("event[%d] (%s) has empty actor", i, ev.EventType)
		}
	}

	// Verify stored records match.
	gotTicket, err := st.GetTicket(ctx, "CO-007")
	if err != nil || gotTicket.Status != "Handoff Tray" {
		t.Fatalf("GetTicket = (%+v, %v), want Status=Handoff Tray", gotTicket, err)
	}
	gotKnock, err := st.GetKnock(ctx, "knock-1")
	if err != nil || gotKnock.Status != "waved_in" || gotKnock.ResolvedAt == nil {
		t.Fatalf("GetKnock = (%+v, %v), want waved_in with ResolvedAt", gotKnock, err)
	}
	gotVerdicts, err := st.ListQAVerdictsByTicket(ctx, "CO-007")
	if err != nil || len(gotVerdicts) != 1 || gotVerdicts[0].Verdict != "PASS" {
		t.Fatalf("ListQAVerdictsByTicket = (%+v, %v), want 1 PASS", gotVerdicts, err)
	}
	gotSuccessions, err := st.ListSuccessionsBySeat(ctx, "backend-lead")
	if err != nil || len(gotSuccessions) != 1 || gotSuccessions[0].Mode != "selective" {
		t.Fatalf("ListSuccessionsBySeat = (%+v, %v), want 1 selective", gotSuccessions, err)
	}
	gotCEO, err := st.GetCEOState(ctx)
	if err != nil || gotCEO.DoorOpen || !gotCEO.LastPresenceAt.Equal(presenceAt) {
		t.Fatalf("GetCEOState = (%+v, %v), want DoorOpen=false, LastPresenceAt=%v", gotCEO, err, presenceAt)
	}
}

func TestEventsTableIsImmutable(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	ev, err := st.AppendEvent(ctx, "ceo.direct_task", "seat", "backend-lead", "ceo", map[string]string{"note": "check store"})
	if err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	if _, err := st.writeDB.ExecContext(ctx, `UPDATE events SET actor = 'tampered' WHERE seq = ?`, ev.Seq); err == nil {
		t.Fatalf("expected UPDATE on events to be rejected, but succeeded")
	}
	if _, err := st.writeDB.ExecContext(ctx, `DELETE FROM events WHERE seq = ?`, ev.Seq); err == nil {
		t.Fatalf("expected DELETE on events to be rejected, but succeeded")
	}
	if _, err := st.writeDB.ExecContext(
		ctx,
		`INSERT OR REPLACE INTO events (seq, event_type, entity_type, entity_id, actor, payload, created_at)
		 VALUES (?, 'forged', 'seat', 'backend-lead', 'tampered', '{}', ?)`,
		ev.Seq, formatTime(ev.CreatedAt),
	); err == nil {
		t.Fatalf("expected INSERT OR REPLACE on events to be rejected, but succeeded")
	}
	got, err := st.EventsSinceSeq(ctx, 0)
	if err != nil {
		t.Fatalf("EventsSinceSeq: %v", err)
	}
	if len(got) != 1 || got[0].Actor != "ceo" || got[0].EventType != "ceo.direct_task" {
		t.Fatalf("event row changed after rejected mutations: %+v", got)
	}
}

func TestTransactionalRollbackLeavesNoOrphanStateOrEvents(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	// Case 1: Domain write fails (foreign key violation for non-existent seat_id on knock).
	// Neither knocks nor events should have any rows.
	_, err := st.CreateKnock(ctx, Knock{
		ID:       "knock-orphan-fk",
		SeatID:   "missing-seat",
		Category: "normal",
		Summary:  "Should fail FK",
	}, "missing-seat")
	if err == nil {
		t.Fatalf("expected CreateKnock with missing seat_id to fail FK constraint")
	}
	if seq, err := st.LatestEventSeq(ctx); err != nil || seq != 0 {
		t.Fatalf("LatestEventSeq after failed domain write = (%d, %v), want 0", seq, err)
	}

	// Case 2: Domain write succeeds, then event insert fails inside the same transaction.
	// Install a temporary trigger that aborts event inserts for entity_id == 'CO-ROLLBACK'.
	_, err = st.writeDB.ExecContext(ctx, `
		CREATE TEMP TRIGGER fail_event_for_rollback
		BEFORE INSERT ON events
		WHEN NEW.entity_id = 'CO-ROLLBACK'
		BEGIN
			SELECT RAISE(ABORT, 'simulated event log failure');
		END;
	`)
	if err != nil {
		t.Fatalf("create temp trigger: %v", err)
	}
	defer func() {
		_, _ = st.writeDB.ExecContext(ctx, `DROP TRIGGER IF EXISTS temp.fail_event_for_rollback`)
	}()

	_, err = st.CreateTicket(ctx, Ticket{
		ID:     "CO-ROLLBACK",
		Title:  "Must roll back completely",
		Status: "Backlog",
	}, "boss")
	if err == nil {
		t.Fatalf("expected CreateTicket to fail when event insert aborts")
	}

	// Verify the ticket row was rolled back (no orphan domain state).
	if _, err := st.GetTicket(ctx, "CO-ROLLBACK"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTicket(CO-ROLLBACK) = %v, want ErrNotFound", err)
	}
	// Verify no event row was committed either.
	events, err := st.EventsSince(ctx, EventCursor{})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected 0 events after rollback, got %d", len(events))
	}
}

func TestEventsSinceBySeqAndTimestamp(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	// Deterministic clock so timestamp ordering is exact without sleeping.
	base := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	var tick atomic.Int64
	st.now = func() time.Time {
		n := tick.Add(1)
		return base.Add(time.Duration(n) * time.Second)
	}

	var created []Event
	for i := 1; i <= 5; i++ {
		ev, err := st.CreateTicket(ctx, Ticket{
			ID:     fmt.Sprintf("CO-%03d", i),
			Title:  fmt.Sprintf("Ticket %d", i),
			Status: "Ready",
		}, "boss")
		if err != nil {
			t.Fatalf("CreateTicket %d: %v", i, err)
		}
		created = append(created, ev)
	}

	// Catch-up by sequence number.
	bySeq, err := st.EventsSince(ctx, EventCursor{Seq: 2})
	if err != nil {
		t.Fatalf("EventsSince(Seq=2): %v", err)
	}
	if len(bySeq) != 3 || bySeq[0].Seq != 3 || bySeq[1].Seq != 4 || bySeq[2].Seq != 5 {
		t.Fatalf("EventsSince(Seq=2) got seqs %v, want [3 4 5]", eventSeqs(bySeq))
	}

	// Catch-up by timestamp (after event #3).
	byTime, err := st.EventsSince(ctx, EventCursor{Since: created[2].CreatedAt})
	if err != nil {
		t.Fatalf("EventsSince(Since=ev3): %v", err)
	}
	if len(byTime) != 2 || byTime[0].Seq != 4 || byTime[1].Seq != 5 {
		t.Fatalf("EventsSince(Since=ev3) got seqs %v, want [4 5]", eventSeqs(byTime))
	}

	// Catch-up with limit.
	limited, err := st.EventsSince(ctx, EventCursor{Seq: 1, Limit: 2})
	if err != nil {
		t.Fatalf("EventsSince(Seq=1, Limit=2): %v", err)
	}
	if len(limited) != 2 || limited[0].Seq != 2 || limited[1].Seq != 3 {
		t.Fatalf("EventsSince(Seq=1, Limit=2) got seqs %v, want [2 3]", eventSeqs(limited))
	}

	// Convenience wrappers.
	sinceSeq, err := st.EventsSinceSeq(ctx, 4)
	if err != nil || len(sinceSeq) != 1 || sinceSeq[0].Seq != 5 {
		t.Fatalf("EventsSinceSeq(4) = (%v, %v), want [5]", eventSeqs(sinceSeq), err)
	}
	sinceTime, err := st.EventsSinceTime(ctx, created[3].CreatedAt)
	if err != nil || len(sinceTime) != 1 || sinceTime[0].Seq != 5 {
		t.Fatalf("EventsSinceTime(ev4) = (%v, %v), want [5]", eventSeqs(sinceTime), err)
	}

	// Ambiguous cursor (both Seq and Since) must fail cleanly.
	if _, err := st.EventsSince(ctx, EventCursor{Seq: 1, Since: base}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EventsSince with both Seq and Since err = %v, want ErrInvalidInput", err)
	}
}

func TestConcurrentReadWriteStressNoSQLiteBusy(t *testing.T) {
	ctx := context.Background()
	st, dbPath := openTestStore(t)

	// Also open a second Store handle to the same database file to verify
	// cross-handle WAL + busy_timeout + immediate-tx locking never hits SQLITE_BUSY.
	st2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open second handle: %v", err)
	}
	defer st2.Close()

	// Seed a seat so writers can write both tickets and knocks.
	if _, err := st.UpsertSeat(ctx, Seat{
		ID:     "worker-1",
		Role:   "Backend Lead",
		Kind:   "permanent",
		Status: "working",
	}, "boss"); err != nil {
		t.Fatalf("seed seat: %v", err)
	}

	const (
		numWriters   = 12
		writesPerGor = 20
		numReaders   = 12
	)

	var (
		wg          sync.WaitGroup
		stopReaders atomic.Bool
		errCh       = make(chan error, 100)
	)
	recordErr := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	// Launch concurrent readers hammering EventsSince and ListTickets across both handles.
	for r := 0; r < numReaders; r++ {
		handle := st
		if r%2 == 1 {
			handle = st2
		}
		wg.Add(1)
		go func(h *Store) {
			defer wg.Done()
			var lastSeq int64
			for !stopReaders.Load() {
				evs, err := h.EventsSinceSeq(ctx, lastSeq)
				if err != nil {
					recordErr(fmt.Errorf("reader EventsSinceSeq: %w", err))
					return
				}
				for _, ev := range evs {
					if ev.Seq <= lastSeq {
						recordErr(fmt.Errorf("non-monotone event seq: got %d after %d", ev.Seq, lastSeq))
						return
					}
					lastSeq = ev.Seq
				}
				if _, err := h.ListTickets(ctx); err != nil {
					recordErr(fmt.Errorf("reader ListTickets: %w", err))
					return
				}
			}
		}(handle)
	}

	// Launch concurrent writers across both handles.
	var writeWG sync.WaitGroup
	for w := 0; w < numWriters; w++ {
		handle := st
		if w%2 == 1 {
			handle = st2
		}
		writeWG.Add(1)
		go func(workerID int, h *Store) {
			defer writeWG.Done()
			for i := 0; i < writesPerGor; i++ {
				ticketID := fmt.Sprintf("CO-STRESS-%02d-%03d", workerID, i)
				if _, err := h.CreateTicket(ctx, Ticket{
					ID:          ticketID,
					Title:       "Stress ticket " + ticketID,
					Department:  "Governance & State",
					Status:      "In Progress",
					OwnerSeatID: "worker-1",
				}, fmt.Sprintf("worker-%d", workerID)); err != nil {
					recordErr(fmt.Errorf("writer %d CreateTicket %d: %w", workerID, i, err))
					return
				}
			}
		}(w, handle)
	}

	writeWG.Wait()
	stopReaders.Store(true)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent stress error: %v", err)
	}

	tickets, err := st.ListTickets(ctx)
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	wantWrites := numWriters * writesPerGor
	if len(tickets) != wantWrites {
		t.Fatalf("ticket count = %d, want %d", len(tickets), wantWrites)
	}

	// 1 seed seat event + wantWrites ticket events.
	events, err := st.EventsSince(ctx, EventCursor{})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	wantEvents := 1 + wantWrites
	if len(events) != wantEvents {
		t.Fatalf("event count = %d, want %d", len(events), wantEvents)
	}
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Fatalf("events[%d].Seq = %d, want %d", i, ev.Seq, i+1)
		}
	}
}

func TestRecordQAVerdictAndOverrideRejectHandoffMismatch(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	if _, err := st.UpsertSeat(ctx, Seat{ID: "dev-1", Role: "Backend Lead"}, "boss"); err != nil {
		t.Fatalf("UpsertSeat: %v", err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-100", Title: "First"}, "boss"); err != nil {
		t.Fatalf("CreateTicket CO-100: %v", err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-101", Title: "Second"}, "boss"); err != nil {
		t.Fatalf("CreateTicket CO-101: %v", err)
	}
	if _, err := st.CreateHandoff(ctx, Handoff{
		ID:         "h-100",
		TicketID:   "CO-100",
		SeatID:     "dev-1",
		BaseGitSHA: "aaa",
		HeadSHA:    "bbb",
	}, "dev-1"); err != nil {
		t.Fatalf("CreateHandoff: %v", err)
	}

	seqBefore, err := st.LatestEventSeq(ctx)
	if err != nil {
		t.Fatalf("LatestEventSeq: %v", err)
	}

	// QA verdict with wrong head_sha must fail with ErrInvalidInput.
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID:             "qa-bad-sha",
		HandoffID:      "h-100",
		TicketID:       "CO-100",
		HeadSHA:        "stale-sha",
		Verdict:        "PASS",
		ReviewerSeatID: "qa-1",
	}, "qa-1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RecordQAVerdict wrong head_sha err = %v, want ErrInvalidInput", err)
	}

	// QA verdict with wrong ticket_id must fail with ErrInvalidInput.
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID:             "qa-bad-ticket",
		HandoffID:      "h-100",
		TicketID:       "CO-101",
		HeadSHA:        "bbb",
		Verdict:        "PASS",
		ReviewerSeatID: "qa-1",
	}, "qa-1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RecordQAVerdict wrong ticket_id err = %v, want ErrInvalidInput", err)
	}

	// CEO override with wrong head_sha for linked handoff must fail with ErrInvalidInput.
	if _, err := st.RecordCEOOverride(ctx, CEOOverride{
		ID:        "ovr-bad-sha",
		TicketID:  "CO-100",
		HandoffID: "h-100",
		HeadSHA:   "stale-sha",
		Actor:     "ceo",
		Reason:    "stale",
	}, "ceo"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RecordCEOOverride wrong head_sha err = %v, want ErrInvalidInput", err)
	}

	seqAfter, err := st.LatestEventSeq(ctx)
	if err != nil {
		t.Fatalf("LatestEventSeq after rejected writes: %v", err)
	}
	if seqAfter != seqBefore {
		t.Fatalf("event seq changed from %d to %d on rejected writes", seqBefore, seqAfter)
	}
}

func TestOpenHandlesInMemoryEmptyAndSpecialPaths(t *testing.T) {
	ctx := context.Background()

	if _, err := Open(ctx, "   "); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Open empty path err = %v, want ErrInvalidInput", err)
	}

	mem, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	if _, err := mem.CreateTicket(ctx, Ticket{ID: "CO-MEM", Title: "In memory"}, "boss"); err != nil {
		t.Fatalf("CreateTicket in memory: %v", err)
	}
	if err := mem.Close(); err != nil {
		t.Fatalf("Close(:memory:): %v", err)
	}
	// Double Close must be safe.
	if err := mem.Close(); err != nil {
		t.Fatalf("second Close(:memory:): %v", err)
	}

	specialPath := filepath.Join(t.TempDir(), "dir with spaces #1", "office%20&1.db")
	sp, err := Open(ctx, specialPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", specialPath, err)
	}
	defer sp.Close()

	if _, err := sp.CreateTicket(ctx, Ticket{ID: "CO-SP", Title: "Special path"}, "boss"); err != nil {
		t.Fatalf("CreateTicket special path: %v", err)
	}
	if _, err := os.Stat(specialPath); err != nil {
		t.Fatalf("expected DB file at %q: %v", specialPath, err)
	}

	if runtime.GOOS != "windows" {
		t.Run("question-mark filename", func(t *testing.T) {
			qPath := filepath.Join(t.TempDir(), "dir with spaces #1", "office?.db")
			qp, err := Open(ctx, qPath)
			if err != nil {
				t.Fatalf("Open(%q): %v", qPath, err)
			}
			defer qp.Close()
			if _, err := qp.CreateTicket(ctx, Ticket{ID: "CO-Q", Title: "Question mark path"}, "boss"); err != nil {
				t.Fatalf("CreateTicket question-mark path: %v", err)
			}
			if _, err := os.Stat(qPath); err != nil {
				t.Fatalf("expected DB file at %q: %v", qPath, err)
			}
		})
	}
}

func TestEventsSinceHandlesNonUTCTimestamp(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	var n atomic.Int64
	st.now = func() time.Time {
		return base.Add(time.Duration(n.Add(1)) * time.Second)
	}

	ev1, err := st.AppendEvent(ctx, "a", "t", "1", "boss", nil)
	if err != nil {
		t.Fatalf("AppendEvent 1: %v", err)
	}
	ev2, err := st.AppendEvent(ctx, "b", "t", "2", "boss", nil)
	if err != nil {
		t.Fatalf("AppendEvent 2: %v", err)
	}

	pst := time.FixedZone("PST", -8*3600)
	got, err := st.EventsSinceTime(ctx, ev1.CreatedAt.In(pst))
	if err != nil {
		t.Fatalf("EventsSinceTime PST: %v", err)
	}
	if len(got) != 1 || got[0].Seq != ev2.Seq {
		t.Fatalf("EventsSinceTime PST got %v, want [%d]", eventSeqs(got), ev2.Seq)
	}
}

func TestCEODoorPresenceAndReadPoolPragmas(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	// Verify readDB enforces query_only = 1 and foreign_keys = 1.
	var qo, fk int
	if err := st.readDB.QueryRowContext(ctx, `PRAGMA query_only`).Scan(&qo); err != nil {
		t.Fatalf("readDB PRAGMA query_only: %v", err)
	}
	if qo != 1 {
		t.Fatalf("readDB query_only = %d, want 1", qo)
	}
	if err := st.readDB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("readDB PRAGMA foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("readDB foreign_keys = %d, want 1", fk)
	}

	if _, err := st.SetCEODoor(ctx, false, "ceo"); err != nil {
		t.Fatalf("SetCEODoor: %v", err)
	}
	visit := time.Date(2026, 12, 24, 22, 30, 0, 0, time.UTC)
	if _, err := st.TouchCEOPresence(ctx, visit, "ceo"); err != nil {
		t.Fatalf("TouchCEOPresence: %v", err)
	}
	got, err := st.GetCEOState(ctx)
	if err != nil {
		t.Fatalf("GetCEOState: %v", err)
	}
	if got.DoorOpen {
		t.Fatalf("DoorOpen = true, want false")
	}
	if !got.LastPresenceAt.Equal(visit) {
		t.Fatalf("LastPresenceAt = %v, want %v", got.LastPresenceAt, visit)
	}

	// Verify ErrNotFound on missing records and ErrInvalidInput on empty actor.
	if _, err := st.GetSeat(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSeat(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.GetTicket(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTicket(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.GetBoardCard(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBoardCard(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.GetKnock(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetKnock(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.GetKnockLedger(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetKnockLedger(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.GetHandoff(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetHandoff(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.GetAudit(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAudit(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.UpdateTicketStatus(ctx, "nope", "Done", "boss"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateTicketStatus(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.ResolveKnock(ctx, "nope", "bounced", "no", "boss"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ResolveKnock(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.UpdateHandoffStatus(ctx, "nope", "merged", "boss"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateHandoffStatus(nope) = %v, want ErrNotFound", err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-NO-ACTOR", Title: "Bad"}, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CreateTicket empty actor = %v, want ErrInvalidInput", err)
	}
}

func eventSeqs(events []Event) []int64 {
	out := make([]int64, len(events))
	for i, ev := range events {
		out[i] = ev.Seq
	}
	return out
}

func TestBuildDSNWindowsDrivePath(t *testing.T) {
	winPath := "C:/Users/alice/dir with spaces #1/.office/office.db"
	wantPrefix := "file:///C:/Users/alice/dir%20with%20spaces%20%231/.office/office.db?"

	for _, readOnly := range []bool{false, true} {
		dsn := buildDSN(winPath, false, readOnly)
		if !strings.HasPrefix(dsn, wantPrefix) {
			t.Fatalf("buildDSN(%q, readOnly=%v) = %q, want prefix %q", winPath, readOnly, dsn, wantPrefix)
		}
	}

	lowerDSN := buildDSN("c:/data/office.db", false, false)
	if !strings.HasPrefix(lowerDSN, "file:///c:/data/office.db?") {
		t.Fatalf("buildDSN lowercase drive = %q, want prefix %q", lowerDSN, "file:///c:/data/office.db?")
	}

	posixDSN := buildDSN("/tmp/office.db", false, false)
	if !strings.HasPrefix(posixDSN, "file:///tmp/office.db?") {
		t.Fatalf("buildDSN posix = %q, want prefix %q", posixDSN, "file:///tmp/office.db?")
	}
}

func TestUpsertEventsMatchStoredRecordAndColumnMoveResetsEntryTime(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	t1 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)
	t3 := t1.Add(20 * time.Minute)
	t4 := t1.Add(30 * time.Minute)
	now := t1
	st.now = func() time.Time { return now }

	// 1. UpsertSeat called repeatedly must keep original created_at in both row and event payload.
	if _, err := st.UpsertSeat(ctx, Seat{ID: "dev-1", Role: "Backend", Status: "idle"}, "boss"); err != nil {
		t.Fatalf("first UpsertSeat: %v", err)
	}

	now = t2
	evSeat2, err := st.UpsertSeat(ctx, Seat{ID: "dev-1", Role: "Backend Lead", Status: "working"}, "boss")
	if err != nil {
		t.Fatalf("second UpsertSeat: %v", err)
	}
	var gotSeatEv Seat
	if err := json.Unmarshal(evSeat2.Payload, &gotSeatEv); err != nil {
		t.Fatalf("unmarshal seat event: %v", err)
	}
	gotSeat, err := st.GetSeat(ctx, "dev-1")
	if err != nil {
		t.Fatalf("GetSeat: %v", err)
	}
	if !gotSeat.CreatedAt.Equal(t1) || !gotSeatEv.CreatedAt.Equal(t1) {
		t.Fatalf("seat CreatedAt row=%v event=%v, want both %v", gotSeat.CreatedAt, gotSeatEv.CreatedAt, t1)
	}
	if !gotSeatEv.UpdatedAt.Equal(t2) {
		t.Fatalf("seat event UpdatedAt=%v, want %v", gotSeatEv.UpdatedAt, t2)
	}

	now = t3
	evSeat3, err := st.UpsertSeat(ctx, Seat{ID: "dev-1", Role: "Architect", Status: "working", CreatedAt: t2}, "boss")
	if err != nil {
		t.Fatalf("third UpsertSeat: %v", err)
	}
	if err := json.Unmarshal(evSeat3.Payload, &gotSeatEv); err != nil {
		t.Fatalf("unmarshal third seat event: %v", err)
	}
	if !gotSeatEv.CreatedAt.Equal(t1) {
		t.Fatalf("third seat event CreatedAt=%v, want preserved %v", gotSeatEv.CreatedAt, t1)
	}

	// 2. UpdateTicket must preserve stored created_at in both row and event payload.
	now = t1
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-UPSERT", Title: "Initial", Status: "Ready"}, "boss"); err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	now = t2
	evTkt, err := st.UpdateTicket(ctx, Ticket{ID: "CO-UPSERT", Title: "Updated", Status: "In Progress"}, "boss")
	if err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	var gotTktEv Ticket
	if err := json.Unmarshal(evTkt.Payload, &gotTktEv); err != nil {
		t.Fatalf("unmarshal ticket event: %v", err)
	}
	gotTkt, err := st.GetTicket(ctx, "CO-UPSERT")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if !gotTkt.CreatedAt.Equal(t1) || !gotTktEv.CreatedAt.Equal(t1) {
		t.Fatalf("ticket CreatedAt row=%v event=%v, want both %v", gotTkt.CreatedAt, gotTktEv.CreatedAt, t1)
	}

	// 3. UpsertBoardCard on the same column keeps stored card ID and EnteredColumnAt in both row and event.
	now = t1
	if _, err := st.UpsertBoardCard(ctx, BoardCard{
		ID:              "card-A",
		TicketID:        "CO-UPSERT",
		ColumnName:      "Ready",
		EnteredColumnAt: t1,
	}, "boss"); err != nil {
		t.Fatalf("first UpsertBoardCard: %v", err)
	}

	now = t2
	evCardSameCol, err := st.UpsertBoardCard(ctx, BoardCard{
		ID:         "card-B",
		TicketID:   "CO-UPSERT",
		ColumnName: "Ready",
		Position:   2,
	}, "boss")
	if err != nil {
		t.Fatalf("second UpsertBoardCard (same col): %v", err)
	}
	var gotCardEv BoardCard
	if err := json.Unmarshal(evCardSameCol.Payload, &gotCardEv); err != nil {
		t.Fatalf("unmarshal same-col card event: %v", err)
	}
	gotCard, err := st.GetBoardCard(ctx, "CO-UPSERT")
	if err != nil {
		t.Fatalf("GetBoardCard (same col): %v", err)
	}
	if gotCard.ID != "card-A" || gotCardEv.ID != "card-A" {
		t.Fatalf("card ID row=%q event=%q, want both %q", gotCard.ID, gotCardEv.ID, "card-A")
	}
	if !gotCard.EnteredColumnAt.Equal(t1) || !gotCardEv.EnteredColumnAt.Equal(t1) {
		t.Fatalf("same-col EnteredColumnAt row=%v event=%v, want both %v", gotCard.EnteredColumnAt, gotCardEv.EnteredColumnAt, t1)
	}

	// 4. Moving a loaded card to a new column (leaving old EnteredColumnAt) resets EnteredColumnAt to update time.
	now = t3
	gotCard.ColumnName = "In Progress"
	evCardMove, err := st.UpsertBoardCard(ctx, gotCard, "boss")
	if err != nil {
		t.Fatalf("third UpsertBoardCard (move col): %v", err)
	}
	if err := json.Unmarshal(evCardMove.Payload, &gotCardEv); err != nil {
		t.Fatalf("unmarshal moved card event: %v", err)
	}
	gotCard, err = st.GetBoardCard(ctx, "CO-UPSERT")
	if err != nil {
		t.Fatalf("GetBoardCard (move col): %v", err)
	}
	if !gotCard.EnteredColumnAt.Equal(t3) || !gotCardEv.EnteredColumnAt.Equal(t3) {
		t.Fatalf("moved EnteredColumnAt row=%v event=%v, want both %v", gotCard.EnteredColumnAt, gotCardEv.EnteredColumnAt, t3)
	}

	// 5. Moving column with a different ID and stale EnteredColumnAt still keeps stored ID and resets entry time.
	now = t4
	evCardMove2, err := st.UpsertBoardCard(ctx, BoardCard{
		ID:              "card-C",
		TicketID:        "CO-UPSERT",
		ColumnName:      "QA",
		EnteredColumnAt: t1,
	}, "boss")
	if err != nil {
		t.Fatalf("fourth UpsertBoardCard (move col, new ID): %v", err)
	}
	if err := json.Unmarshal(evCardMove2.Payload, &gotCardEv); err != nil {
		t.Fatalf("unmarshal fourth card event: %v", err)
	}
	gotCard, err = st.GetBoardCard(ctx, "CO-UPSERT")
	if err != nil {
		t.Fatalf("GetBoardCard (fourth): %v", err)
	}
	if gotCard.ID != "card-A" || gotCardEv.ID != "card-A" {
		t.Fatalf("fourth card ID row=%q event=%q, want both %q", gotCard.ID, gotCardEv.ID, "card-A")
	}
	if !gotCard.EnteredColumnAt.Equal(t4) || !gotCardEv.EnteredColumnAt.Equal(t4) {
		t.Fatalf("fourth EnteredColumnAt row=%v event=%v, want both %v", gotCard.EnteredColumnAt, gotCardEv.EnteredColumnAt, t4)
	}
}

func TestEventsSinceSameTimestampAndLimitValidation(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	sameTime := time.Date(2026, 12, 24, 19, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return sameTime }

	ev1, err := st.AppendEvent(ctx, "a", "t", "1", "boss", nil)
	if err != nil {
		t.Fatalf("AppendEvent 1: %v", err)
	}
	ev2, err := st.AppendEvent(ctx, "b", "t", "2", "boss", nil)
	if err != nil {
		t.Fatalf("AppendEvent 2: %v", err)
	}
	ev3, err := st.AppendEvent(ctx, "c", "t", "3", "boss", nil)
	if err != nil {
		t.Fatalf("AppendEvent 3: %v", err)
	}

	// Combining Since with Limit > 0 is rejected so callers cannot lose tied rows by paging on timestamp.
	if _, err := st.EventsSince(ctx, EventCursor{Since: sameTime.Add(-time.Second), Limit: 1}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EventsSince(Since, Limit>0) err = %v, want ErrInvalidInput", err)
	}

	// Strict timestamp comparison excludes rows sharing the checkpoint timestamp.
	sameOrAfter, err := st.EventsSinceTime(ctx, sameTime)
	if err != nil {
		t.Fatalf("EventsSinceTime(sameTime): %v", err)
	}
	if len(sameOrAfter) != 0 {
		t.Fatalf("EventsSinceTime(sameTime) got seqs %v, want empty", eventSeqs(sameOrAfter))
	}

	// Sequence cursor with Limit pages cleanly across tied timestamps without losing events.
	page1, err := st.EventsSince(ctx, EventCursor{Seq: 0, Limit: 2})
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if len(page1) != 2 || page1[0].Seq != ev1.Seq || page1[1].Seq != ev2.Seq {
		t.Fatalf("page1 got seqs %v, want [%d %d]", eventSeqs(page1), ev1.Seq, ev2.Seq)
	}
	page2, err := st.EventsSince(ctx, EventCursor{Seq: page1[1].Seq, Limit: 2})
	if err != nil {
		t.Fatalf("page2: %v", err)
	}
	if len(page2) != 1 || page2[0].Seq != ev3.Seq {
		t.Fatalf("page2 got seqs %v, want [%d]", eventSeqs(page2), ev3.Seq)
	}
}

func TestSubmitAndCompleteHandoffAtomicTransactions(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Handoff", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}

	ev1, sup1, err := st.SubmitHandoff(ctx, Handoff{
		ID:         "h-1",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "bbbb2222",
	}, "backend-lead")
	if err != nil || ev1.EventType != "handoff.submitted" || len(sup1) != 0 {
		t.Fatalf("SubmitHandoff(h-1) = (%+v, %v, %v)", ev1, sup1, err)
	}

	// Second active submit while h-1 is submitted must fail with ErrConflict.
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID:         "h-2",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "cccc3333",
	}, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("SubmitHandoff(locked) err = %v, want ErrConflict", err)
	}

	// Mark h-1 qa_failed, then SubmitHandoff(h-2) atomically supersedes h-1 and creates h-2.
	if _, err := st.UpdateHandoffStatus(ctx, "h-1", "qa_failed", "qa"); err != nil {
		t.Fatal(err)
	}
	_, sup2, err := st.SubmitHandoff(ctx, Handoff{
		ID:         "h-2",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "cccc3333",
	}, "backend-lead")
	if err != nil || len(sup2) != 1 || sup2[0] != "h-1" {
		t.Fatalf("SubmitHandoff(h-2) sup=%v err=%v", sup2, err)
	}

	// RevertHandoffSubmission atomically reverts h-2 and restores h-1 to qa_failed.
	if err := st.RevertHandoffSubmission(ctx, "h-2", sup2, "backend-lead"); err != nil {
		t.Fatalf("RevertHandoffSubmission: %v", err)
	}
	h1, _ := st.GetHandoff(ctx, "h-1")
	h2, _ := st.GetHandoff(ctx, "h-2")
	if h1.Status != "qa_failed" || h2.Status != "superseded" {
		t.Fatalf("after revert: h1=%q h2=%q, want qa_failed and superseded", h1.Status, h2.Status)
	}

	// Re-submit h-3 and complete merge atomically with status + merge.completed event.
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID:         "h-3",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "dddd4444",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}
	mergeEv, err := st.CompleteHandoffMerge(ctx, "h-3", "CO-009", "merge-service", map[string]string{
		"handoff_id":       "h-3",
		"merge_commit_sha": "eeee5555",
	})
	if err != nil || mergeEv.EventType != "merge.completed" {
		t.Fatalf("CompleteHandoffMerge = (%+v, %v)", mergeEv, err)
	}
	h3, _ := st.GetHandoff(ctx, "h-3")
	if h3.Status != "merged" {
		t.Fatalf("h-3 status = %q, want merged", h3.Status)
	}
	if _, err := st.CompleteHandoffMerge(ctx, "h-3", "CO-009", "merge-service", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("second CompleteHandoffMerge err = %v, want ErrConflict", err)
	}
}

func TestSubmitHandoffAtomic_RollbackAndIncompleteReconciliation(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertSeat(ctx, Seat{ID: "qa-verifier", Role: "qa_verifier", Department: "Quality", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Atomic", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}

	// 1. beforeCommit failure rolls back the entire transaction cleanly.
	diskErr := errors.New("simulated disk full")
	if _, _, err := st.SubmitHandoffAtomic(ctx, Handoff{
		ID:         "h-rollback",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "bbbb2222",
	}, "backend-lead", nil, func([]string) error {
		return diskErr
	}); !errors.Is(err, diskErr) {
		t.Fatalf("SubmitHandoffAtomic(beforeCommit err) = %v, want %v", err, diskErr)
	}
	if rows, err := st.ListHandoffsByTicket(ctx, "CO-009"); err != nil || len(rows) != 0 {
		t.Fatalf("expected 0 handoffs after rolled-back SubmitHandoffAtomic, got %d (err=%v)", len(rows), err)
	}

	// 2. Incomplete submitted row (no verdicts/overrides) can be superseded when callback confirms.
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID:         "h-crashed",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "bbbb2222",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}
	_, sup, err := st.SubmitHandoffAtomic(ctx, Handoff{
		ID:         "h-recovered",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "bbbb2222",
	}, "backend-lead", func(existing Handoff, _ []Handoff) (bool, error) {
		return existing.ID == "h-crashed", nil
	}, nil)
	if err != nil || len(sup) != 1 || sup[0] != "h-crashed" {
		t.Fatalf("SubmitHandoffAtomic(reconcile) sup=%v err=%v", sup, err)
	}

	// 3. Once a QA verdict exists for a submitted row, reconciliation is refused even if callback returns true.
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID:             "v-1",
		HandoffID:      "h-recovered",
		TicketID:       "CO-009",
		HeadSHA:        "bbbb2222",
		Verdict:        "PASS",
		ReviewerSeatID: "qa-verifier",
		Summary:        "pass",
	}, "qa-verifier"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoffAtomic(ctx, Handoff{
		ID:         "h-blocked",
		TicketID:   "CO-009",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "cccc3333",
	}, "backend-lead", func(Handoff, []Handoff) (bool, error) {
		return true, nil
	}, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("SubmitHandoffAtomic(with QA verdict) err = %v, want ErrConflict", err)
	}

	// 4. Ticket-level CEO override (empty handoff_id) blocks incomplete reconciliation.
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-010", Title: "Override Guard", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID:         "h-ovr-crashed",
		TicketID:   "CO-010",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "eeee5555",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordCEOOverride(ctx, CEOOverride{
		ID:       "ovr-ticket-null-hid",
		TicketID: "CO-010",
		HeadSHA:  "eeee5555",
		Actor:    "ceo",
		Reason:   "ticket-level override",
	}, "ceo"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoffAtomic(ctx, Handoff{
		ID:         "h-ovr-blocked",
		TicketID:   "CO-010",
		SeatID:     "backend-lead",
		BaseGitSHA: "aaaa1111",
		HeadSHA:    "ffff6666",
	}, "backend-lead", func(Handoff, []Handoff) (bool, error) {
		return true, nil
	}, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("SubmitHandoffAtomic(with ticket-level CEO override) err = %v, want ErrConflict", err)
	}

	// 5. Two-phase merge claim: Phase 1 locks out competing same-ticket/handoff writes,
	//    Release frees the claim cleanly, expired claims reclaim cleanly, and Phase 2
	//    atomically finalizes merged + events and locks out subsequent verdicts/status changes.
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	claim1, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-1", 4242, 2*time.Minute, nil, func(snap MergeSnapshot) (MergeClaimDecision, error) {
		if snap.Ticket.ID != "CO-009" || len(snap.Verdicts) != 1 {
			t.Fatalf("unexpected MergeSnapshot: ticket=%q verdicts=%d", snap.Ticket.ID, len(snap.Verdicts))
		}
		return MergeClaimDecision{HandoffID: "h-recovered", Actor: "merge-service"}, nil
	})
	if err != nil || claim1.ClaimID != "claim-1" || claim1.HandoffID != "h-recovered" {
		t.Fatalf("ClaimHandoffMerge(claim-1) = (%+v, %v)", claim1, err)
	}
	// While claim-1 is active: competing claim, QA verdict, status change, and submit fail fast with ErrConflict.
	if _, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-dup", 4243, 2*time.Minute, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-recovered", Actor: "merge-service"}, nil
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("competing ClaimHandoffMerge err = %v, want ErrConflict", err)
	}
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID: "v-during-claim", HandoffID: "h-recovered", TicketID: "CO-009", HeadSHA: "bbbb2222",
		Verdict: "FAIL", ReviewerSeatID: "qa-verifier", Summary: "during claim",
	}, "qa-verifier"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RecordQAVerdict during active claim err = %v, want ErrConflict", err)
	}
	if _, err := st.UpdateHandoffStatus(ctx, "h-recovered", "qa_failed", "qa-verifier"); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateHandoffStatus during active claim err = %v, want ErrConflict", err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-during-claim", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "cccc3333",
	}, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("SubmitHandoff during active claim err = %v, want ErrConflict", err)
	}
	// Unrelated ticket writes succeed unblocked while CO-009 is claimed.
	if _, err := st.AppendEvent(ctx, "heartbeat.ping", "daemon", "d-1", "daemon", nil); err != nil {
		t.Fatalf("unrelated AppendEvent during active claim failed: %v", err)
	}

	// Wrong claim_id cannot release or finalize claim-1.
	if err := st.ReleaseHandoffMergeClaim(ctx, "CO-009", "h-recovered", "wrong-claim"); err != nil {
		t.Fatalf("ReleaseHandoffMergeClaim(wrong-claim): %v", err)
	}
	if _, err := st.FinalizeHandoffMerge(ctx, "CO-009", "h-recovered", "wrong-claim", "merge-service", true, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("FinalizeHandoffMerge(wrong-claim) err = %v, want ErrConflict", err)
	}
	// Advance clock past TTL: expired claim is reclaimed cleanly by claim-2.
	now = now.Add(3 * time.Minute)
	claim2, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-2", 4244, 2*time.Minute, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-recovered", Actor: "merge-service"}, nil
	})
	if err != nil || claim2.ClaimID != "claim-2" {
		t.Fatalf("ClaimHandoffMerge(reclaim expired) = (%+v, %v)", claim2, err)
	}
	// Explicit release frees the claim immediately.
	if err := st.ReleaseHandoffMergeClaim(ctx, "CO-009", "h-recovered", "claim-2"); err != nil {
		t.Fatalf("ReleaseHandoffMergeClaim(claim-2): %v", err)
	}
	claim3, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-3", 4245, 2*time.Minute, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-recovered", Actor: "merge-service"}, nil
	})
	if err != nil || claim3.ClaimID != "claim-3" {
		t.Fatalf("ClaimHandoffMerge(after release) = (%+v, %v)", claim3, err)
	}
	ev, err := st.FinalizeHandoffMerge(ctx, "CO-009", "h-recovered", "claim-3", "merge-service", true, map[string]string{"handoff_id": "h-recovered"})
	if err != nil || ev.EventType != "merge.completed" {
		t.Fatalf("FinalizeHandoffMerge = (%+v, %v)", ev, err)
	}
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID:             "v-after-merge",
		HandoffID:      "h-recovered",
		TicketID:       "CO-009",
		HeadSHA:        "bbbb2222",
		Verdict:        "FAIL",
		ReviewerSeatID: "qa-verifier",
		Summary:        "too late",
	}, "qa-verifier"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RecordQAVerdict(merged handoff) err = %v, want ErrConflict", err)
	}
	if _, err := st.UpdateHandoffStatus(ctx, "h-recovered", "qa_failed", "qa-verifier"); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateHandoffStatus(merged handoff) err = %v, want ErrConflict", err)
	}

	// 6. If a merge claim expires and a QA FAIL lands before Phase 2, FinalizeHandoffMerge
	//    with requireNoQAFail=true refuses to mark the vetoed handoff merged.
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-011", Title: "Post-Expiry Veto", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-exp-veto", TicketID: "CO-011", SeatID: "backend-lead", BaseGitSHA: "aaaa1111", HeadSHA: "77778888",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID: "v-pass-exp", HandoffID: "h-exp-veto", TicketID: "CO-011", HeadSHA: "77778888",
		Verdict: "PASS", ReviewerSeatID: "qa-verifier", Summary: "pass",
	}, "qa-verifier"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimHandoffMerge(ctx, "CO-011", "claim-exp", 9001, time.Minute, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-exp-veto", Actor: "merge-service"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID: "v-fail-after-exp", HandoffID: "h-exp-veto", TicketID: "CO-011", HeadSHA: "77778888",
		Verdict: "FAIL", ReviewerSeatID: "qa-verifier", Summary: "veto after lease expired",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict(FAIL after claim expiry): %v", err)
	}
	if _, err := st.FinalizeHandoffMerge(ctx, "CO-011", "h-exp-veto", "claim-exp", "merge-service", true, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("FinalizeHandoffMerge(post-expiry QA FAIL) err = %v, want ErrConflict", err)
	}
}

func TestMergeClaimBlocksCreateHandoffAndRevertHandoffSubmission(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Claim Guard", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-010", Title: "Unrelated Ticket", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}

	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-old-failed", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "bbbb2222",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateHandoffStatus(ctx, "h-old-failed", "qa_failed", "qa-verifier"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-claimed", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "cccc3333",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}

	if _, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-guard", 7777, 2*time.Minute, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-claimed", Actor: "merge-service"}, nil
	}); err != nil {
		t.Fatalf("ClaimHandoffMerge: %v", err)
	}

	// 1. CreateHandoff on the claimed ticket must fail fast with ErrConflict.
	if _, err := st.CreateHandoff(ctx, Handoff{
		ID: "h-bypass-create", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "dddd4444",
	}, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateHandoff during active merge claim err = %v, want ErrConflict", err)
	}

	// 2. RevertHandoffSubmission targeting the claimed handoff must fail fast with ErrConflict.
	if err := st.RevertHandoffSubmission(ctx, "h-claimed", []string{"h-old-failed"}, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RevertHandoffSubmission(claimed handoff) err = %v, want ErrConflict", err)
	}
	hClaimed, err := st.GetHandoff(ctx, "h-claimed")
	if err != nil || hClaimed.Status != "submitted" {
		t.Fatalf("h-claimed status = %q (err=%v), want preserved submitted", hClaimed.Status, err)
	}

	// 3. RevertHandoffSubmission targeting a sibling handoff on the same ticket or listing
	//    the claimed handoff in restoreQAFailedIDs must also fail fast with ErrConflict.
	if err := st.RevertHandoffSubmission(ctx, "h-old-failed", nil, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RevertHandoffSubmission(same ticket sibling) err = %v, want ErrConflict", err)
	}
	if _, err := st.CreateHandoff(ctx, Handoff{
		ID: "h-other-tkt", TicketID: "CO-010", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "eeee5555",
	}, "backend-lead"); err != nil {
		t.Fatalf("CreateHandoff(unrelated ticket CO-010) failed: %v", err)
	}
	if err := st.RevertHandoffSubmission(ctx, "h-other-tkt", []string{"h-claimed"}, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RevertHandoffSubmission(claimed in restoreQAFailedIDs) err = %v, want ErrConflict", err)
	}

	// 4. After releasing the claim, both CreateHandoff and RevertHandoffSubmission succeed.
	if err := st.ReleaseHandoffMergeClaim(ctx, "CO-009", "h-claimed", "claim-guard"); err != nil {
		t.Fatalf("ReleaseHandoffMergeClaim: %v", err)
	}
	if err := st.RevertHandoffSubmission(ctx, "h-claimed", []string{"h-old-failed"}, "backend-lead"); err != nil {
		t.Fatalf("RevertHandoffSubmission after release: %v", err)
	}
	if _, err := st.CreateHandoff(ctx, Handoff{
		ID: "h-after-release", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "ffff6666",
	}, "backend-lead"); err != nil {
		t.Fatalf("CreateHandoff after release: %v", err)
	}
}

func TestMergeClaimRenewAndLiveOwnerReclaimGuard(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertSeat(ctx, Seat{ID: "qa-verifier", Role: "qa_verifier", Department: "Quality", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Renew Guard", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-renew", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "bbbb2222",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}

	// Input validation for RenewHandoffMergeClaim.
	if _, err := st.RenewHandoffMergeClaim(ctx, "", "h-renew", "c1", time.Minute); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RenewHandoffMergeClaim empty ticket err = %v, want ErrInvalidInput", err)
	}
	if _, err := st.RenewHandoffMergeClaim(ctx, "CO-009", "h-renew", "c1", 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RenewHandoffMergeClaim zero ttl err = %v, want ErrInvalidInput", err)
	}

	claim1, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-live", 5150, time.Minute, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-renew", Actor: "merge-service"}, nil
	})
	if err != nil {
		t.Fatalf("ClaimHandoffMerge: %v", err)
	}

	// Wrong claim ID cannot renew.
	if _, err := st.RenewHandoffMergeClaim(ctx, "CO-009", "h-renew", "wrong-claim", time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatalf("RenewHandoffMergeClaim(wrong claim) err = %v, want ErrConflict", err)
	}

	// Advance 40s (before 60s expiry) and renew for another 60s -> expires at +100s.
	now = now.Add(40 * time.Second)
	newExp, err := st.RenewHandoffMergeClaim(ctx, "CO-009", "h-renew", claim1.ClaimID, time.Minute)
	if err != nil {
		t.Fatalf("RenewHandoffMergeClaim(active): %v", err)
	}
	if !newExp.Equal(now.Add(time.Minute)) {
		t.Fatalf("newExp = %v, want %v", newExp, now.Add(time.Minute))
	}

	// Advance to +80s (past original 60s TTL, within renewed 100s TTL):
	// QA FAIL and competing claim MUST still fail fast with ErrConflict.
	now = now.Add(40 * time.Second)
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID: "v-fail-renewed", HandoffID: "h-renew", TicketID: "CO-009", HeadSHA: "bbbb2222",
		Verdict: "FAIL", ReviewerSeatID: "qa-verifier", Summary: "blocked by renewed claim",
	}, "qa-verifier"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RecordQAVerdict during renewed claim err = %v, want ErrConflict", err)
	}
	if _, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-steal-renewed", 6161, time.Minute, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-renew", Actor: "merge-service"}, nil
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("competing ClaimHandoffMerge during renewed claim err = %v, want ErrConflict", err)
	}

	// Advance past renewed TTL (+120s total):
	// 1. RenewHandoffMergeClaim rejects an already-expired claim with ErrConflict.
	now = now.Add(40 * time.Second)
	if _, err := st.RenewHandoffMergeClaim(ctx, "CO-009", "h-renew", claim1.ClaimID, time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatalf("RenewHandoffMergeClaim(expired) err = %v, want ErrConflict", err)
	}
	// 2. ClaimHandoffMerge with live owner_pid refuses to steal even past TTL.
	liveCheckCalled := false
	if _, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-live-guard", 6162, time.Minute, func(pid int) bool {
		liveCheckCalled = true
		return pid == 5150
	}, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-renew", Actor: "merge-service"}, nil
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("ClaimHandoffMerge(expired but live owner PID) err = %v, want ErrConflict", err)
	}
	if !liveCheckCalled {
		t.Fatalf("expected isOwnerAlive callback to be invoked on expired claim")
	}

	// 3. Once owner_pid is dead, ClaimHandoffMerge reclaims the expired claim cleanly.
	claim2, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-reclaimed", 6163, time.Minute, func(pid int) bool {
		return false
	}, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-renew", Actor: "merge-service"}, nil
	})
	if err != nil || claim2.ClaimID != "claim-reclaimed" {
		t.Fatalf("ClaimHandoffMerge(dead owner PID) = (%+v, %v)", claim2, err)
	}

	// 4. After releasing claim2, RenewHandoffMergeClaim returns ErrConflict.
	if err := st.ReleaseHandoffMergeClaim(ctx, "CO-009", "h-renew", claim2.ClaimID); err != nil {
		t.Fatalf("ReleaseHandoffMergeClaim: %v", err)
	}
	if _, err := st.RenewHandoffMergeClaim(ctx, "CO-009", "h-renew", claim2.ClaimID, time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatalf("RenewHandoffMergeClaim(released) err = %v, want ErrConflict", err)
	}
}

func TestMergeClaimBoundedLiveOwnerGuard_ReclaimsPastGraceAndCorruptExpiry(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	now := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Bounded Guard", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-bound", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "bbbb2222",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}

	alwaysAlive := func(pid int) bool { return pid == 5150 }

	// 1. Leaked claim with live owner PID (e.g. own service process after failed release):
	//    protected within grace window past expires_at, reclaimed once past grace.
	if _, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-leaked", 5150, time.Minute, alwaysAlive, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-bound", Actor: "merge-service"}, nil
	}); err != nil {
		t.Fatalf("ClaimHandoffMerge(initial): %v", err)
	}

	// 20s past expires_at (within 1m grace): still protected for live owner.
	now = now.Add(80 * time.Second)
	if _, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-too-soon", 5150, time.Minute, alwaysAlive, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-bound", Actor: "merge-service"}, nil
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("ClaimHandoffMerge(within live-owner grace) err = %v, want ErrConflict", err)
	}

	// Past expires_at + grace (1m + 1m + 1s): MUST reclaim even though owner PID is still alive.
	now = now.Add(41 * time.Second)
	reclaimed, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-past-grace", 5150, time.Minute, alwaysAlive, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-bound", Actor: "merge-service"}, nil
	})
	if err != nil || reclaimed.ClaimID != "claim-past-grace" {
		t.Fatalf("ClaimHandoffMerge(past live-owner grace) = (%+v, %v), want reclaimed claim-past-grace", reclaimed, err)
	}

	// 2. Long-renewed claim (span > defaultMaxMergeClaimLiveOwnerGrace): grace is capped at 2m past expires_at.
	for i := 0; i < 6; i++ {
		now = now.Add(45 * time.Second)
		if _, err := st.RenewHandoffMergeClaim(ctx, "CO-009", "h-bound", reclaimed.ClaimID, time.Minute); err != nil {
			t.Fatalf("RenewHandoffMergeClaim(%d): %v", i, err)
		}
	}
	// Advance to expires_at + 2m + 1s (total +3m1s from last renewal): must reclaim despite live PID.
	now = now.Add(3*time.Minute + time.Second)
	reclaimedCapped, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-capped", 5150, time.Minute, alwaysAlive, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-bound", Actor: "merge-service"}, nil
	})
	if err != nil || reclaimedCapped.ClaimID != "claim-capped" {
		t.Fatalf("ClaimHandoffMerge(past capped grace) = (%+v, %v), want reclaimed claim-capped", reclaimedCapped, err)
	}

	// 3. Corrupt/unparseable expires_at must NOT wedge the ticket even when owner PID is alive.
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE handoff_merge_claims SET expires_at = 'not-a-timestamp' WHERE ticket_id = 'CO-009'`); err != nil {
		t.Fatalf("corrupt expires_at: %v", err)
	}
	reclaimedCorrupt, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-corrupt-exp", 5150, time.Minute, alwaysAlive, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-bound", Actor: "merge-service"}, nil
	})
	if err != nil || reclaimedCorrupt.ClaimID != "claim-corrupt-exp" {
		t.Fatalf("ClaimHandoffMerge(corrupt expires_at + live PID) = (%+v, %v), want reclaimed claim-corrupt-exp", reclaimedCorrupt, err)
	}

	// 4. Corrupt/unparseable claimed_at on an expired row must NOT wedge the ticket either.
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE handoff_merge_claims SET claimed_at = 'bad-claimed' WHERE ticket_id = 'CO-009'`); err != nil {
		t.Fatalf("corrupt claimed_at: %v", err)
	}
	now = now.Add(65 * time.Second)
	reclaimedCorruptClaimed, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-corrupt-claimed", 5150, time.Minute, alwaysAlive, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-bound", Actor: "merge-service"}, nil
	})
	if err != nil || reclaimedCorruptClaimed.ClaimID != "claim-corrupt-claimed" {
		t.Fatalf("ClaimHandoffMerge(corrupt claimed_at + live PID) = (%+v, %v), want reclaimed claim-corrupt-claimed", reclaimedCorruptClaimed, err)
	}
}

func TestMergeClaimNonMergeWritersRespectBoundedLiveOwnerGuard(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	now := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertSeat(ctx, Seat{ID: "qa-verifier", Role: "qa_verifier", Department: "Quality", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Writer Guard", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-guard", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "bbbb2222",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}

	alive := true
	st.SetMergeClaimOwnerPolicy(func(pid int) bool { return alive && pid == 5150 }, 0)

	claim, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-live-writers", 5150, time.Minute, func(pid int) bool { return alive && pid == 5150 }, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-guard", Actor: "merge-service"}, nil
	})
	if err != nil {
		t.Fatalf("ClaimHandoffMerge: %v", err)
	}

	// Advance 15s past expires_at (still within 1m grace window while owner PID 5150 is alive):
	// ALL non-merge writers MUST reject with ErrConflict and preserve the claim row.
	now = now.Add(75 * time.Second)

	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID: "v-fail-grace", HandoffID: "h-guard", TicketID: "CO-009", HeadSHA: "bbbb2222",
		Verdict: "FAIL", ReviewerSeatID: "qa-verifier", Summary: "during grace",
	}, "qa-verifier"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RecordQAVerdict during live-owner grace err = %v, want ErrConflict", err)
	}
	if _, err := st.UpdateHandoffStatus(ctx, "h-guard", "qa_failed", "qa-verifier"); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateHandoffStatus during live-owner grace err = %v, want ErrConflict", err)
	}
	if _, err := st.CreateHandoff(ctx, Handoff{
		ID: "h-create-grace", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "cccc3333",
	}, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateHandoff during live-owner grace err = %v, want ErrConflict", err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-submit-grace", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "cccc3333",
	}, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("SubmitHandoff during live-owner grace err = %v, want ErrConflict", err)
	}
	if err := st.RevertHandoffSubmission(ctx, "h-guard", nil, "backend-lead"); !errors.Is(err, ErrConflict) {
		t.Fatalf("RevertHandoffSubmission during live-owner grace err = %v, want ErrConflict", err)
	}

	// Verify claim row is still intact so FinalizeHandoffMerge could still commit.
	var remainingClaim string
	if err := st.readDB.QueryRowContext(ctx, `SELECT claim_id FROM handoff_merge_claims WHERE ticket_id = 'CO-009'`).Scan(&remainingClaim); err != nil || remainingClaim != claim.ClaimID {
		t.Fatalf("claim row after blocked writers = (%q, %v), want %q", remainingClaim, err, claim.ClaimID)
	}

	// Advance past expires_at + grace (+46s -> +121s total): leaked row MUST be pruned even while owner PID is alive.
	now = now.Add(46 * time.Second)
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID: "v-fail-past-grace", HandoffID: "h-guard", TicketID: "CO-009", HeadSHA: "bbbb2222",
		Verdict: "FAIL", ReviewerSeatID: "qa-verifier", Summary: "past grace",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict past live-owner grace failed: %v", err)
	}
	if _, err := st.UpdateHandoffStatus(ctx, "h-guard", "qa_failed", "qa-verifier"); err != nil {
		t.Fatalf("UpdateHandoffStatus(qa_failed) past live-owner grace failed: %v", err)
	}

	// Dead owner PID past expires_at is pruned immediately without waiting for grace.
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-dead-owner", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "dddd4444",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-dead", 5150, time.Minute, func(pid int) bool { return alive && pid == 5150 }, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-dead-owner", Actor: "merge-service"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	alive = false
	now = now.Add(61 * time.Second)
	if _, err := st.RecordQAVerdict(ctx, QAVerdict{
		ID: "v-fail-dead-owner", HandoffID: "h-dead-owner", TicketID: "CO-009", HeadSHA: "dddd4444",
		Verdict: "FAIL", ReviewerSeatID: "qa-verifier", Summary: "dead owner",
	}, "qa-verifier"); err != nil {
		t.Fatalf("RecordQAVerdict(expired + dead owner) failed: %v", err)
	}
}

func TestMergeClaimTimestampsSampledInsideTx(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)
	st.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	setNow := func(ts time.Time) {
		clockMu.Lock()
		now = ts
		clockMu.Unlock()
	}

	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Tx Clock", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-tx-clock", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "bbbb2222",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}

	claim, err := st.ClaimHandoffMerge(ctx, "CO-009", "claim-tx-clock", 9001, 100*time.Millisecond, nil, func(MergeSnapshot) (MergeClaimDecision, error) {
		return MergeClaimDecision{HandoffID: "h-tx-clock", Actor: "merge-service"}, nil
	})
	if err != nil {
		t.Fatalf("ClaimHandoffMerge: %v", err)
	}

	// Hold the single write connection open while the clock advances past expires_at.
	conn, err := st.writeDB.Conn(ctx)
	if err != nil {
		t.Fatalf("writeDB.Conn: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		_ = conn.Close()
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}

	renewErrCh := make(chan error, 1)
	go func() {
		_, rErr := st.RenewHandoffMergeClaim(ctx, "CO-009", "h-tx-clock", claim.ClaimID, 100*time.Millisecond)
		renewErrCh <- rErr
	}()

	time.Sleep(40 * time.Millisecond)
	setNow(claim.ExpiresAt.Add(50 * time.Millisecond))
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		_ = conn.Close()
		t.Fatalf("COMMIT: %v", err)
	}
	_ = conn.Close()

	if rErr := <-renewErrCh; !errors.Is(rErr, ErrConflict) {
		t.Fatalf("RenewHandoffMergeClaim after wait past expiry = %v, want ErrConflict", rErr)
	}

	// Same check for ClaimHandoffMerge: the inserted ClaimedAt/ExpiresAt reflect the post-wait clock.
	conn2, err := st.writeDB.Conn(ctx)
	if err != nil {
		t.Fatalf("writeDB.Conn(2): %v", err)
	}
	if _, err := conn2.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		_ = conn2.Close()
		t.Fatalf("BEGIN IMMEDIATE(2): %v", err)
	}
	claimCh := make(chan MergeClaim, 1)
	claimErrCh := make(chan error, 1)
	go func() {
		c, cErr := st.ClaimHandoffMerge(ctx, "CO-009", "claim-tx-clock-2", 9002, 100*time.Millisecond, func(int) bool { return false }, func(MergeSnapshot) (MergeClaimDecision, error) {
			return MergeClaimDecision{HandoffID: "h-tx-clock", Actor: "merge-service"}, nil
		})
		claimCh <- c
		claimErrCh <- cErr
	}()

	postWaitNow := claim.ExpiresAt.Add(5 * time.Second)
	time.Sleep(40 * time.Millisecond)
	setNow(postWaitNow)
	if _, err := conn2.ExecContext(ctx, `COMMIT`); err != nil {
		_ = conn2.Close()
		t.Fatalf("COMMIT(2): %v", err)
	}
	_ = conn2.Close()

	if cErr := <-claimErrCh; cErr != nil {
		t.Fatalf("ClaimHandoffMerge(2): %v", cErr)
	}
	claim2 := <-claimCh
	if !claim2.ClaimedAt.Equal(postWaitNow) {
		t.Fatalf("claim2.ClaimedAt = %v, want post-wait %v", claim2.ClaimedAt, postWaitNow)
	}
}

func TestRollbackHandoffManifest_SkipsCommittedRow(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	if _, err := st.UpsertSeat(ctx, Seat{ID: "backend-lead", Role: "lead", Department: "Governance & State", Kind: "permanent", Status: "active"}, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, Ticket{ID: "CO-009", Title: "Rollback Guard", Department: "Governance & State", Status: "In Progress", OwnerSeatID: "backend-lead", BaseBranch: "main"}, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SubmitHandoff(ctx, Handoff{
		ID: "h-committed", TicketID: "CO-009", SeatID: "backend-lead",
		BaseGitSHA: "aaaa1111", HeadSHA: "bbbb2222",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}

	called := false
	rolledBack, err := st.RollbackHandoffManifest(ctx, "h-committed", func() error {
		called = true
		return nil
	})
	if err != nil || rolledBack || called {
		t.Fatalf("RollbackHandoffManifest(committed) = (%v, %v, called=%v), want (false, nil, called=false)", rolledBack, err, called)
	}

	rolledBack, err = st.RollbackHandoffManifest(ctx, "h-missing", func() error {
		called = true
		return nil
	})
	if err != nil || !rolledBack || !called {
		t.Fatalf("RollbackHandoffManifest(missing) = (%v, %v, called=%v), want (true, nil, called=true)", rolledBack, err, called)
	}
}
