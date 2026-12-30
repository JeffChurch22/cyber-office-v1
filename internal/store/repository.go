package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// --- Seats ---

const seatSelectQuery = `
	SELECT id, role, department, kind, model, status,
	       desk_path, conversation_id, active_ticket_id, created_at, updated_at
	FROM seats WHERE id = ?
`

// UpsertSeat inserts or updates a seat and logs a seat.upserted event in the same transaction.
func (s *Store) UpsertSeat(ctx context.Context, seat Seat, actor string) (Event, error) {
	if strings.TrimSpace(seat.ID) == "" || strings.TrimSpace(seat.Role) == "" {
		return Event{}, fmt.Errorf("%w: seat id and role are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if seat.Kind == "" {
		seat.Kind = "permanent"
	}
	if seat.Status == "" {
		seat.Status = "idle"
	}

	now := s.now().UTC()
	nowStr := formatTime(now)
	seat.UpdatedAt = now
	if seat.CreatedAt.IsZero() {
		seat.CreatedAt = now
	}

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO seats (
				id, role, department, kind, model, status,
				desk_path, conversation_id, active_ticket_id, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				role             = excluded.role,
				department       = excluded.department,
				kind             = excluded.kind,
				model            = excluded.model,
				status           = excluded.status,
				desk_path        = excluded.desk_path,
				conversation_id  = excluded.conversation_id,
				active_ticket_id = excluded.active_ticket_id,
				updated_at       = excluded.updated_at
		`,
			seat.ID, seat.Role, seat.Department, seat.Kind, seat.Model, seat.Status,
			seat.DeskPath, seat.ConversationID, seat.ActiveTicketID, formatTime(seat.CreatedAt), nowStr,
		)
		if err != nil {
			return fmt.Errorf("store: upsert seat %q: %w", seat.ID, err)
		}
		stored, err := scanSeat(tx.QueryRowContext(ctx, seatSelectQuery, seat.ID))
		if err != nil {
			return err
		}
		ev, err = s.appendEventTx(ctx, tx, "seat.upserted", "seat", stored.ID, actor, stored)
		return err
	})
	return ev, err
}

// GetSeat returns one seat by ID or ErrNotFound.
func (s *Store) GetSeat(ctx context.Context, id string) (Seat, error) {
	return scanSeat(s.readDB.QueryRowContext(ctx, seatSelectQuery, id))
}

// ListSeats returns all seats ordered by ID.
func (s *Store) ListSeats(ctx context.Context) ([]Seat, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, role, department, kind, model, status,
		       desk_path, conversation_id, active_ticket_id, created_at, updated_at
		FROM seats ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("store: list seats: %w", err)
	}
	defer rows.Close()

	out := make([]Seat, 0)
	for rows.Next() {
		seat, err := scanSeat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, seat)
	}
	return out, rows.Err()
}

// --- Tickets ---

// CreateTicket inserts a new ticket and logs a ticket.created event in the same transaction.
func (s *Store) CreateTicket(ctx context.Context, ticket Ticket, actor string) (Event, error) {
	if strings.TrimSpace(ticket.ID) == "" || strings.TrimSpace(ticket.Title) == "" {
		return Event{}, fmt.Errorf("%w: ticket id and title are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if ticket.Status == "" {
		ticket.Status = "Backlog"
	}
	if ticket.Priority == "" {
		ticket.Priority = "P1"
	}
	if ticket.FastLaneClass == "" {
		ticket.FastLaneClass = "Standard"
	}
	if ticket.BaseBranch == "" {
		ticket.BaseBranch = "main"
	}

	now := s.now().UTC()
	ticket.CreatedAt = now
	ticket.UpdatedAt = now
	nowStr := formatTime(now)

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO tickets (
				id, title, description, milestone, department, status, priority,
				fast_lane_class, owner_seat_id, owner_role, agy_model,
				estimate_pts, worktree_path, base_branch, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			ticket.ID, ticket.Title, ticket.Description, ticket.Milestone, ticket.Department,
			ticket.Status, ticket.Priority, ticket.FastLaneClass, nullableString(ticket.OwnerSeatID),
			ticket.OwnerRole, ticket.AgyModel, ticket.EstimatePts, ticket.WorktreePath,
			ticket.BaseBranch, nowStr, nowStr,
		)
		if err != nil {
			return fmt.Errorf("store: create ticket %q: %w", ticket.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "ticket.created", "ticket", ticket.ID, actor, ticket)
		return err
	})
	return ev, err
}

// UpdateTicketStatus updates a ticket's status and logs a ticket.status_changed event in the same transaction.
func (s *Store) UpdateTicketStatus(ctx context.Context, ticketID, status, actor string) (Event, error) {
	if strings.TrimSpace(ticketID) == "" || strings.TrimSpace(status) == "" {
		return Event{}, fmt.Errorf("%w: ticket_id and status are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := s.now().UTC()
	nowStr := formatTime(now)

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var prevStatus string
		err := tx.QueryRowContext(ctx, `SELECT status FROM tickets WHERE id = ?`, ticketID).Scan(&prevStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("store: read ticket %q: %w", ticketID, err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE tickets SET status = ?, updated_at = ? WHERE id = ?`,
			status, nowStr, ticketID,
		); err != nil {
			return fmt.Errorf("store: update ticket status %q: %w", ticketID, err)
		}

		ev, err = s.appendEventTx(ctx, tx, "ticket.status_changed", "ticket", ticketID, actor, map[string]string{
			"ticket_id":   ticketID,
			"from_status": prevStatus,
			"to_status":   status,
		})
		return err
	})
	return ev, err
}

const ticketSelectQuery = `
	SELECT id, title, description, milestone, department, status, priority,
	       fast_lane_class, owner_seat_id, owner_role, agy_model,
	       estimate_pts, worktree_path, base_branch, created_at, updated_at
	FROM tickets WHERE id = ?
`

// UpdateTicket updates all mutable fields on an existing ticket and logs a ticket.updated event in the same transaction.
func (s *Store) UpdateTicket(ctx context.Context, ticket Ticket, actor string) (Event, error) {
	if strings.TrimSpace(ticket.ID) == "" || strings.TrimSpace(ticket.Title) == "" || strings.TrimSpace(ticket.Status) == "" {
		return Event{}, fmt.Errorf("%w: ticket id, title, and status are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := s.now().UTC()
	ticket.UpdatedAt = now
	nowStr := formatTime(now)

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE tickets SET
				title = ?, description = ?, milestone = ?, department = ?,
				status = ?, priority = ?, fast_lane_class = ?, owner_seat_id = ?,
				owner_role = ?, agy_model = ?, estimate_pts = ?,
				worktree_path = ?, base_branch = ?, updated_at = ?
			WHERE id = ?
		`,
			ticket.Title, ticket.Description, ticket.Milestone, ticket.Department,
			ticket.Status, ticket.Priority, ticket.FastLaneClass, nullableString(ticket.OwnerSeatID),
			ticket.OwnerRole, ticket.AgyModel, ticket.EstimatePts,
			ticket.WorktreePath, ticket.BaseBranch, nowStr, ticket.ID,
		)
		if err != nil {
			return fmt.Errorf("store: update ticket %q: %w", ticket.ID, err)
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return ErrNotFound
		}
		stored, err := scanTicket(tx.QueryRowContext(ctx, ticketSelectQuery, ticket.ID))
		if err != nil {
			return err
		}
		ev, err = s.appendEventTx(ctx, tx, "ticket.updated", "ticket", stored.ID, actor, stored)
		return err
	})
	return ev, err
}

// GetTicket returns one ticket by ID or ErrNotFound.
func (s *Store) GetTicket(ctx context.Context, id string) (Ticket, error) {
	return scanTicket(s.readDB.QueryRowContext(ctx, ticketSelectQuery, id))
}

// ListTickets returns all tickets ordered by ID.
func (s *Store) ListTickets(ctx context.Context) ([]Ticket, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, title, description, milestone, department, status, priority,
		       fast_lane_class, owner_seat_id, owner_role, agy_model,
		       estimate_pts, worktree_path, base_branch, created_at, updated_at
		FROM tickets ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("store: list tickets: %w", err)
	}
	defer rows.Close()

	out := make([]Ticket, 0)
	for rows.Next() {
		tkt, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tkt)
	}
	return out, rows.Err()
}

// --- Board Cards ---

const boardCardSelectQuery = `
	SELECT id, ticket_id, column_name, department, owner_badge,
	       risk_tag, alert_state, position, entered_column_at, updated_at
	FROM board_cards WHERE ticket_id = ?
`

// UpsertBoardCard inserts or updates a board card and logs a board_card.upserted event in the same transaction.
func (s *Store) UpsertBoardCard(ctx context.Context, card BoardCard, actor string) (Event, error) {
	if strings.TrimSpace(card.ID) == "" || strings.TrimSpace(card.TicketID) == "" {
		return Event{}, fmt.Errorf("%w: board card id and ticket_id are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if card.ColumnName == "" {
		card.ColumnName = "Backlog"
	}
	if card.AlertState == "" {
		card.AlertState = "normal"
	}

	now := s.now().UTC()
	if card.EnteredColumnAt.IsZero() {
		card.EnteredColumnAt = now
	}
	card.UpdatedAt = now

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO board_cards (
				id, ticket_id, column_name, department, owner_badge,
				risk_tag, alert_state, position, entered_column_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(ticket_id) DO UPDATE SET
				column_name       = excluded.column_name,
				department        = excluded.department,
				owner_badge       = excluded.owner_badge,
				risk_tag          = excluded.risk_tag,
				alert_state       = excluded.alert_state,
				position          = excluded.position,
				entered_column_at = CASE
					WHEN board_cards.column_name != excluded.column_name THEN excluded.updated_at
					ELSE board_cards.entered_column_at
				END,
				updated_at        = excluded.updated_at
		`,
			card.ID, card.TicketID, card.ColumnName, card.Department, card.OwnerBadge,
			card.RiskTag, card.AlertState, card.Position, formatTime(card.EnteredColumnAt), formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: upsert board card %q: %w", card.TicketID, err)
		}
		stored, err := scanBoardCard(tx.QueryRowContext(ctx, boardCardSelectQuery, card.TicketID))
		if err != nil {
			return err
		}
		ev, err = s.appendEventTx(ctx, tx, "board_card.upserted", "board_card", stored.TicketID, actor, stored)
		return err
	})
	return ev, err
}

// GetBoardCard returns the board card for a ticket or ErrNotFound.
func (s *Store) GetBoardCard(ctx context.Context, ticketID string) (BoardCard, error) {
	return scanBoardCard(s.readDB.QueryRowContext(ctx, boardCardSelectQuery, ticketID))
}

// ListBoardCards returns all board cards ordered by department, column, and position.
func (s *Store) ListBoardCards(ctx context.Context) ([]BoardCard, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, ticket_id, column_name, department, owner_badge,
		       risk_tag, alert_state, position, entered_column_at, updated_at
		FROM board_cards ORDER BY department ASC, column_name ASC, position ASC, ticket_id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("store: list board cards: %w", err)
	}
	defer rows.Close()

	out := make([]BoardCard, 0)
	for rows.Next() {
		c, err := scanBoardCard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// --- Knocks & Knock Ledgers ---

// CreateKnock inserts a knock row and logs a knock.created event in the same transaction.
func (s *Store) CreateKnock(ctx context.Context, knock Knock, actor string) (Event, error) {
	if strings.TrimSpace(knock.ID) == "" || strings.TrimSpace(knock.SeatID) == "" ||
		strings.TrimSpace(knock.Category) == "" || strings.TrimSpace(knock.Summary) == "" {
		return Event{}, fmt.Errorf("%w: knock id, seat_id, category, and summary are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if knock.Status == "" {
		knock.Status = "pending"
	}

	now := s.now().UTC()
	knock.CreatedAt = now

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO knocks (
				id, seat_id, category, status, summary, ticket_id,
				cost, resolution_note, resolved_by, created_at, resolved_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			knock.ID, knock.SeatID, knock.Category, knock.Status, knock.Summary,
			nullableString(knock.TicketID), knock.Cost, knock.ResolutionNote,
			knock.ResolvedBy, formatTime(now), nullableTime(knock.ResolvedAt),
		)
		if err != nil {
			return fmt.Errorf("store: create knock %q: %w", knock.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "knock.created", "knock", knock.ID, actor, knock)
		return err
	})
	return ev, err
}

// ResolveKnock updates a knock's status and logs a knock.resolved event in the same transaction.
func (s *Store) ResolveKnock(ctx context.Context, knockID, status, resolutionNote, actor string) (Event, error) {
	if strings.TrimSpace(knockID) == "" || strings.TrimSpace(status) == "" {
		return Event{}, fmt.Errorf("%w: knock_id and status are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := s.now().UTC()
	nowStr := formatTime(now)

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE knocks
			SET status = ?, resolution_note = ?, resolved_by = ?, resolved_at = ?
			WHERE id = ?
		`, status, resolutionNote, actor, nowStr, knockID)
		if err != nil {
			return fmt.Errorf("store: resolve knock %q: %w", knockID, err)
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return ErrNotFound
		}
		ev, err = s.appendEventTx(ctx, tx, "knock.resolved", "knock", knockID, actor, map[string]string{
			"knock_id":        knockID,
			"status":          status,
			"resolution_note": resolutionNote,
			"resolved_by":     actor,
		})
		return err
	})
	return ev, err
}

// GetKnock returns one knock by ID or ErrNotFound.
func (s *Store) GetKnock(ctx context.Context, id string) (Knock, error) {
	row := s.readDB.QueryRowContext(ctx, `
		SELECT id, seat_id, category, status, summary, ticket_id,
		       cost, resolution_note, resolved_by, created_at, resolved_at
		FROM knocks WHERE id = ?
	`, id)
	return scanKnock(row)
}

// ListKnocks returns knocks ordered by creation time, optionally filtered by status.
func (s *Store) ListKnocks(ctx context.Context, statusFilter string) ([]Knock, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(statusFilter) == "" {
		rows, err = s.readDB.QueryContext(ctx, `
			SELECT id, seat_id, category, status, summary, ticket_id,
			       cost, resolution_note, resolved_by, created_at, resolved_at
			FROM knocks ORDER BY created_at ASC, id ASC
		`)
	} else {
		rows, err = s.readDB.QueryContext(ctx, `
			SELECT id, seat_id, category, status, summary, ticket_id,
			       cost, resolution_note, resolved_by, created_at, resolved_at
			FROM knocks WHERE status = ? ORDER BY created_at ASC, id ASC
		`, statusFilter)
	}
	if err != nil {
		return nil, fmt.Errorf("store: list knocks: %w", err)
	}
	defer rows.Close()

	out := make([]Knock, 0)
	for rows.Next() {
		k, err := scanKnock(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// UpsertKnockLedger updates a seat's knock ledger and logs a knock_ledger.updated event in the same transaction.
func (s *Store) UpsertKnockLedger(ctx context.Context, ledger KnockLedger, actor string) (Event, error) {
	if strings.TrimSpace(ledger.SeatID) == "" {
		return Event{}, fmt.Errorf("%w: seat_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := s.now().UTC()
	if ledger.LastRefillAt.IsZero() {
		ledger.LastRefillAt = now
	}
	ledger.UpdatedAt = now

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO knock_ledgers (
				seat_id, balance, debt, bounced_attempts,
				last_refill_at, last_bounce_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(seat_id) DO UPDATE SET
				balance          = excluded.balance,
				debt             = excluded.debt,
				bounced_attempts = excluded.bounced_attempts,
				last_refill_at   = excluded.last_refill_at,
				last_bounce_at   = excluded.last_bounce_at,
				updated_at       = excluded.updated_at
		`,
			ledger.SeatID, ledger.Balance, ledger.Debt, ledger.BouncedAttempts,
			formatTime(ledger.LastRefillAt), nullableTime(ledger.LastBounceAt), formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: upsert knock ledger %q: %w", ledger.SeatID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "knock_ledger.updated", "knock_ledger", ledger.SeatID, actor, ledger)
		return err
	})
	return ev, err
}

// GetKnockLedger returns a seat's knock ledger or ErrNotFound.
func (s *Store) GetKnockLedger(ctx context.Context, seatID string) (KnockLedger, error) {
	var (
		l             KnockLedger
		lastRefillStr string
		lastBounceStr sql.NullString
		updatedAtStr  string
	)
	err := s.readDB.QueryRowContext(ctx, `
		SELECT seat_id, balance, debt, bounced_attempts, last_refill_at, last_bounce_at, updated_at
		FROM knock_ledgers WHERE seat_id = ?
	`, seatID).Scan(
		&l.SeatID, &l.Balance, &l.Debt, &l.BouncedAttempts,
		&lastRefillStr, &lastBounceStr, &updatedAtStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return KnockLedger{}, ErrNotFound
	}
	if err != nil {
		return KnockLedger{}, fmt.Errorf("store: get knock ledger %q: %w", seatID, err)
	}
	if l.LastRefillAt, err = parseTime(lastRefillStr); err != nil {
		return KnockLedger{}, err
	}
	if l.LastBounceAt, err = parseOptionalTime(lastBounceStr); err != nil {
		return KnockLedger{}, err
	}
	if l.UpdatedAt, err = parseTime(updatedAtStr); err != nil {
		return KnockLedger{}, err
	}
	return l, nil
}

// --- Handoffs ---

// CreateHandoff inserts a handoff tray submission and logs a handoff.submitted event in the same transaction.
func (s *Store) CreateHandoff(ctx context.Context, handoff Handoff, actor string) (Event, error) {
	if strings.TrimSpace(handoff.ID) == "" || strings.TrimSpace(handoff.TicketID) == "" ||
		strings.TrimSpace(handoff.SeatID) == "" || strings.TrimSpace(handoff.BaseGitSHA) == "" ||
		strings.TrimSpace(handoff.HeadSHA) == "" {
		return Event{}, fmt.Errorf("%w: handoff id, ticket_id, seat_id, base_git_sha, and head_sha are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if handoff.Status == "" {
		handoff.Status = "submitted"
	}

	now := s.now().UTC()
	handoff.CreatedAt = now
	handoff.UpdatedAt = now
	nowStr := formatTime(now)

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if err := s.ensureNoActiveTicketMergeClaimTx(ctx, tx, handoff.TicketID, nowStr); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO handoffs (
				id, ticket_id, seat_id, base_git_sha, head_sha, spec_version,
				qa_check_cmd, staged_artifact_or_url, diff_stat, handoff_path,
				status, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			handoff.ID, handoff.TicketID, handoff.SeatID, handoff.BaseGitSHA, handoff.HeadSHA,
			handoff.SpecVersion, handoff.QACheckCmd, handoff.StagedArtifactOrURL,
			handoff.DiffStat, handoff.HandoffPath, handoff.Status, nowStr, nowStr,
		)
		if err != nil {
			return fmt.Errorf("store: create handoff %q: %w", handoff.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "handoff.submitted", "handoff", handoff.ID, actor, handoff)
		return err
	})
	return ev, err
}

// SubmitHandoff atomically checks that no active handoff locks the ticket,
// supersedes any prior qa_failed handoffs, inserts the new handoff row, and
// appends all corresponding events in a single immediate SQLite transaction.
func (s *Store) SubmitHandoff(ctx context.Context, handoff Handoff, actor string) (Event, []string, error) {
	return s.SubmitHandoffAtomic(ctx, handoff, actor, nil, nil)
}

// SubmitHandoffAtomic atomically checks that no active handoff locks the ticket,
// supersedes any prior qa_failed handoffs (and optionally any crashed incomplete
// "submitted" row confirmed by canSupersedeIncomplete that has zero QA verdicts
// or CEO overrides), inserts the new handoff row, runs beforeCommit while still
// holding the SQLite write lock, and commits all mutations atomically.
func (s *Store) SubmitHandoffAtomic(
	ctx context.Context,
	handoff Handoff,
	actor string,
	canSupersedeIncomplete func(existing Handoff, ticketHandoffs []Handoff) (bool, error),
	beforeCommit func(supersededIDs []string) error,
) (Event, []string, error) {
	if strings.TrimSpace(handoff.ID) == "" || strings.TrimSpace(handoff.TicketID) == "" ||
		strings.TrimSpace(handoff.SeatID) == "" || strings.TrimSpace(handoff.BaseGitSHA) == "" ||
		strings.TrimSpace(handoff.HeadSHA) == "" {
		return Event{}, nil, fmt.Errorf("%w: handoff id, ticket_id, seat_id, base_git_sha, and head_sha are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, nil, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if handoff.Status == "" {
		handoff.Status = "submitted"
	}

	now := s.now().UTC()
	handoff.CreatedAt = now
	handoff.UpdatedAt = now
	nowStr := formatTime(now)

	type supersedeTarget struct {
		id         string
		fromStatus string
		reason     string
	}

	var (
		ev            Event
		supersededIDs []string
	)
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if err := s.ensureNoActiveTicketMergeClaimTx(ctx, tx, handoff.TicketID, nowStr); err != nil {
			return err
		}

		rows, err := tx.QueryContext(ctx, `
			SELECT id, ticket_id, seat_id, base_git_sha, head_sha, spec_version,
			       qa_check_cmd, staged_artifact_or_url, diff_stat, handoff_path,
			       status, created_at, updated_at
			FROM handoffs
			WHERE ticket_id = ?
			ORDER BY created_at ASC, id ASC
		`, handoff.TicketID)
		if err != nil {
			return fmt.Errorf("store: list handoffs for %q: %w", handoff.TicketID, err)
		}
		var existingRows []Handoff
		for rows.Next() {
			h, err := scanHandoff(rows)
			if err != nil {
				_ = rows.Close()
				return fmt.Errorf("store: scan handoff lock check: %w", err)
			}
			existingRows = append(existingRows, h)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		var targets []supersedeTarget
		for _, existing := range existingRows {
			switch existing.Status {
			case "superseded":
				continue
			case "qa_failed":
				targets = append(targets, supersedeTarget{id: existing.ID, fromStatus: "qa_failed"})
			case "submitted":
				if canSupersedeIncomplete != nil {
					var verdictCount, overrideCount int
					if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM qa_verdicts WHERE handoff_id = ?`, existing.ID).Scan(&verdictCount); err != nil {
						return fmt.Errorf("store: count verdicts for %q: %w", existing.ID, err)
					}
					if err := tx.QueryRowContext(ctx, `
						SELECT COUNT(*) FROM ceo_overrides
						WHERE handoff_id = ?
						   OR (ticket_id = ? AND head_sha = ? AND (handoff_id IS NULL OR handoff_id = ''))
					`, existing.ID, existing.TicketID, existing.HeadSHA).Scan(&overrideCount); err != nil {
						return fmt.Errorf("store: count overrides for %q: %w", existing.ID, err)
					}
					if verdictCount == 0 && overrideCount == 0 {
						incomplete, checkErr := canSupersedeIncomplete(existing, existingRows)
						if checkErr != nil {
							return checkErr
						}
						if incomplete {
							targets = append(targets, supersedeTarget{
								id:         existing.ID,
								fromStatus: "submitted",
								reason:     "crashed_incomplete_submission",
							})
							continue
						}
					}
				}
				return fmt.Errorf("%w: ticket %q already has handoff %q in status %q", ErrConflict, handoff.TicketID, existing.ID, existing.Status)
			default:
				return fmt.Errorf("%w: ticket %q already has handoff %q in status %q", ErrConflict, handoff.TicketID, existing.ID, existing.Status)
			}
		}

		supIDs := make([]string, 0, len(targets))
		for _, target := range targets {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE handoffs SET status = 'superseded', updated_at = ? WHERE id = ?`,
				nowStr, target.id,
			); err != nil {
				return fmt.Errorf("store: supersede handoff %q: %w", target.id, err)
			}
			payload := map[string]string{
				"handoff_id":  target.id,
				"from_status": target.fromStatus,
				"to_status":   "superseded",
			}
			if target.reason != "" {
				payload["reason"] = target.reason
			}
			if _, err := s.appendEventTx(ctx, tx, "handoff.status_changed", "handoff", target.id, actor, payload); err != nil {
				return err
			}
			supIDs = append(supIDs, target.id)
		}
		supersededIDs = supIDs

		_, err = tx.ExecContext(ctx, `
			INSERT INTO handoffs (
				id, ticket_id, seat_id, base_git_sha, head_sha, spec_version,
				qa_check_cmd, staged_artifact_or_url, diff_stat, handoff_path,
				status, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			handoff.ID, handoff.TicketID, handoff.SeatID, handoff.BaseGitSHA, handoff.HeadSHA,
			handoff.SpecVersion, handoff.QACheckCmd, handoff.StagedArtifactOrURL,
			handoff.DiffStat, handoff.HandoffPath, handoff.Status, nowStr, nowStr,
		)
		if err != nil {
			return fmt.Errorf("store: create handoff %q: %w", handoff.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "handoff.submitted", "handoff", handoff.ID, actor, handoff)
		if err != nil {
			return err
		}
		if beforeCommit != nil {
			if err := beforeCommit(supIDs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Event{}, nil, err
	}
	return ev, supersededIDs, nil
}

// RevertHandoffSubmission atomically marks a failed submission as superseded
// and restores previously superseded qa_failed handoffs in one transaction.
func (s *Store) RevertHandoffSubmission(ctx context.Context, newHandoffID string, restoreQAFailedIDs []string, actor string) error {
	if strings.TrimSpace(newHandoffID) == "" || strings.TrimSpace(actor) == "" {
		return fmt.Errorf("%w: handoff_id and actor are required", ErrInvalidInput)
	}
	nowStr := formatTime(s.now().UTC())
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if err := s.ensureNoActiveHandoffMergeClaimTx(ctx, tx, newHandoffID, nowStr); err != nil {
			return err
		}
		var (
			newTicketID string
			prevStatus  string
		)
		err := tx.QueryRowContext(ctx, `SELECT ticket_id, status FROM handoffs WHERE id = ?`, newHandoffID).Scan(&newTicketID, &prevStatus)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: read handoff %q for revert: %w", newHandoffID, err)
		}
		newExists := err == nil
		if newExists {
			if err := s.ensureNoActiveTicketMergeClaimTx(ctx, tx, newTicketID, nowStr); err != nil {
				return err
			}
			if prevStatus == "merged" {
				return fmt.Errorf("%w: handoff %q is already merged", ErrConflict, newHandoffID)
			}
		}

		type restoreTarget struct {
			id     string
			status string
		}
		targets := make([]restoreTarget, 0, len(restoreQAFailedIDs))
		for _, id := range restoreQAFailedIDs {
			if err := s.ensureNoActiveHandoffMergeClaimTx(ctx, tx, id, nowStr); err != nil {
				return err
			}
			var tktID, st string
			if err := tx.QueryRowContext(ctx, `SELECT ticket_id, status FROM handoffs WHERE id = ?`, id).Scan(&tktID, &st); err != nil {
				return fmt.Errorf("store: read superseded handoff %q: %w", id, err)
			}
			if err := s.ensureNoActiveTicketMergeClaimTx(ctx, tx, tktID, nowStr); err != nil {
				return err
			}
			if st == "merged" {
				return fmt.Errorf("%w: handoff %q is already merged", ErrConflict, id)
			}
			targets = append(targets, restoreTarget{id: id, status: st})
		}

		if newExists && prevStatus != "superseded" {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE handoffs SET status = 'superseded', updated_at = ? WHERE id = ?`,
				nowStr, newHandoffID,
			); err != nil {
				return fmt.Errorf("store: revert handoff %q: %w", newHandoffID, err)
			}
			if _, err := s.appendEventTx(ctx, tx, "handoff.status_changed", "handoff", newHandoffID, actor, map[string]string{
				"handoff_id":  newHandoffID,
				"from_status": prevStatus,
				"to_status":   "superseded",
			}); err != nil {
				return err
			}
		}
		for _, target := range targets {
			if target.status == "qa_failed" {
				continue
			}
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE handoffs SET status = 'qa_failed', updated_at = ? WHERE id = ?`,
				nowStr, target.id,
			); err != nil {
				return fmt.Errorf("store: restore handoff %q to qa_failed: %w", target.id, err)
			}
			if _, err := s.appendEventTx(ctx, tx, "handoff.status_changed", "handoff", target.id, actor, map[string]string{
				"handoff_id":  target.id,
				"from_status": target.status,
				"to_status":   "qa_failed",
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// mergeClaimGraceWindow computes the bounded grace window past expires_at
// for a claim row. If expires_at is not after claimed_at, grace is 0 so
// corrupt rows never wedge the ticket.
func mergeClaimGraceWindow(claimedAt, expiresAt time.Time, maxGrace time.Duration) time.Duration {
	if maxGrace <= 0 {
		maxGrace = defaultMaxMergeClaimLiveOwnerGrace
	}
	span := expiresAt.Sub(claimedAt)
	if span <= 0 {
		return 0
	}
	if span > maxGrace {
		return maxGrace
	}
	return span
}

// isMergeClaimProtected reports whether a handoff_merge_claims row blocks
// reclamation or pruning at now. Active (unexpired) claims always block.
// Expired claims block only while ownerPID > 0, isOwnerAlive reports true,
// both claimed_at and expires_at parse cleanly, and now is strictly before
// expires_at + min(expires_at - claimed_at, maxGrace). Unparseable timestamps
// never wedge a ticket.
func isMergeClaimProtected(
	now time.Time,
	ownerPID int,
	claimedAtStr, expiresAtStr string,
	isOwnerAlive func(pid int) bool,
	maxGrace time.Duration,
) (protected bool, active bool) {
	expiresAt, expErr := parseTime(expiresAtStr)
	if expErr != nil {
		return false, false
	}
	if now.Before(expiresAt) {
		return true, true
	}
	if isOwnerAlive == nil || ownerPID <= 0 {
		return false, false
	}
	claimedAt, clErr := parseTime(claimedAtStr)
	if clErr != nil {
		return false, false
	}
	grace := mergeClaimGraceWindow(claimedAt, expiresAt, maxGrace)
	if grace <= 0 || !now.Before(expiresAt.Add(grace)) {
		return false, false
	}
	if isOwnerAlive(ownerPID) {
		return true, false
	}
	return false, false
}

func (s *Store) ensureNoActiveTicketMergeClaimTx(ctx context.Context, tx *sql.Tx, ticketID, nowStr string) error {
	now, parseErr := parseTime(nowStr)
	if parseErr != nil {
		now = s.now().UTC()
	}
	aliveFn, maxGrace := s.mergeClaimOwnerPolicy()

	var (
		claimedHandoffID string
		ownerPID         int
		claimedAtStr     string
		expiresAtStr     string
	)
	claimErr := tx.QueryRowContext(
		ctx,
		`SELECT handoff_id, owner_pid, claimed_at, expires_at FROM handoff_merge_claims WHERE ticket_id = ? LIMIT 1`,
		ticketID,
	).Scan(&claimedHandoffID, &ownerPID, &claimedAtStr, &expiresAtStr)
	if errors.Is(claimErr, sql.ErrNoRows) {
		return nil
	}
	if claimErr != nil {
		return fmt.Errorf("store: check merge claim for ticket %q: %w", ticketID, claimErr)
	}
	if protected, active := isMergeClaimProtected(now, ownerPID, claimedAtStr, expiresAtStr, aliveFn, maxGrace); protected {
		if active {
			return fmt.Errorf("%w: ticket %q has an active merge claim for handoff %q", ErrConflict, ticketID, claimedHandoffID)
		}
		return fmt.Errorf("%w: ticket %q merge claim for handoff %q is still held by live pid %d", ErrConflict, ticketID, claimedHandoffID, ownerPID)
	}
	if _, delErr := tx.ExecContext(
		ctx,
		`DELETE FROM handoff_merge_claims WHERE ticket_id = ?`,
		ticketID,
	); delErr != nil {
		return fmt.Errorf("store: prune expired merge claim for ticket %q: %w", ticketID, delErr)
	}
	return nil
}

func (s *Store) ensureNoActiveHandoffMergeClaimTx(ctx context.Context, tx *sql.Tx, handoffID, nowStr string) error {
	now, parseErr := parseTime(nowStr)
	if parseErr != nil {
		now = s.now().UTC()
	}
	aliveFn, maxGrace := s.mergeClaimOwnerPolicy()

	var (
		claimedTicketID string
		ownerPID        int
		claimedAtStr    string
		expiresAtStr    string
	)
	claimErr := tx.QueryRowContext(
		ctx,
		`SELECT ticket_id, owner_pid, claimed_at, expires_at FROM handoff_merge_claims WHERE handoff_id = ? LIMIT 1`,
		handoffID,
	).Scan(&claimedTicketID, &ownerPID, &claimedAtStr, &expiresAtStr)
	if errors.Is(claimErr, sql.ErrNoRows) {
		return nil
	}
	if claimErr != nil {
		return fmt.Errorf("store: check merge claim for handoff %q: %w", handoffID, claimErr)
	}
	if protected, active := isMergeClaimProtected(now, ownerPID, claimedAtStr, expiresAtStr, aliveFn, maxGrace); protected {
		if active {
			return fmt.Errorf("%w: handoff %q has an active merge claim", ErrConflict, handoffID)
		}
		return fmt.Errorf("%w: handoff %q merge claim is still held by live pid %d", ErrConflict, handoffID, ownerPID)
	}
	if _, delErr := tx.ExecContext(
		ctx,
		`DELETE FROM handoff_merge_claims WHERE handoff_id = ?`,
		handoffID,
	); delErr != nil {
		return fmt.Errorf("store: prune expired merge claim for handoff %q: %w", handoffID, delErr)
	}
	return nil
}

// MergeSnapshot carries the transaction-consistent ticket, handoffs, QA
// verdicts, and CEO overrides loaded inside ClaimHandoffMerge.
type MergeSnapshot struct {
	Ticket    Ticket
	Handoffs  []Handoff
	Verdicts  []QAVerdict
	Overrides []CEOOverride
}

// MergeClaimDecision identifies the approved handoff and actor chosen inside
// ClaimHandoffMerge's short Phase 1 validation callback.
type MergeClaimDecision struct {
	HandoffID string
	Actor     string
}

// ClaimHandoffMerge runs Phase 1 of a two-phase merge in a short BEGIN IMMEDIATE
// SQLite transaction (zero subprocesses): it rejects competing active claims,
// reclaims any expired claim for ticketID whose owner process is no longer alive
// (when isOwnerAlive is non-nil), loads a consistent MergeSnapshot, invokes
// selectAndApprove to validate exact-head approval in memory, and inserts a
// short-lived row into handoff_merge_claims.
//
// Callbacks MUST NOT invoke other *Store methods or spawn subprocesses.
func (s *Store) ClaimHandoffMerge(
	ctx context.Context,
	ticketID, claimID string,
	ownerPID int,
	leaseTTL time.Duration,
	isOwnerAlive func(pid int) bool,
	selectAndApprove func(snap MergeSnapshot) (MergeClaimDecision, error),
) (MergeClaim, error) {
	if strings.TrimSpace(ticketID) == "" || strings.TrimSpace(claimID) == "" {
		return MergeClaim{}, fmt.Errorf("%w: ticket_id and claim_id are required", ErrInvalidInput)
	}
	if leaseTTL <= 0 {
		return MergeClaim{}, fmt.Errorf("%w: leaseTTL must be positive", ErrInvalidInput)
	}
	if selectAndApprove == nil {
		return MergeClaim{}, fmt.Errorf("%w: selectAndApprove callback is required", ErrInvalidInput)
	}

	policyAlive, maxGrace := s.mergeClaimOwnerPolicy()
	effectiveAlive := isOwnerAlive
	if effectiveAlive == nil {
		effectiveAlive = policyAlive
	}

	var claim MergeClaim
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		now := s.now().UTC()
		nowStr := formatTime(now)
		expiresAt := now.Add(leaseTTL)
		expiresStr := formatTime(expiresAt)

		var (
			existingHandoffID  string
			existingOwnerPID   int
			existingClaimedStr string
			existingExpiresStr string
		)
		err := tx.QueryRowContext(
			ctx,
			`SELECT handoff_id, owner_pid, claimed_at, expires_at FROM handoff_merge_claims WHERE ticket_id = ?`,
			ticketID,
		).Scan(&existingHandoffID, &existingOwnerPID, &existingClaimedStr, &existingExpiresStr)
		if err == nil {
			if protected, active := isMergeClaimProtected(now, existingOwnerPID, existingClaimedStr, existingExpiresStr, effectiveAlive, maxGrace); protected {
				if active {
					return fmt.Errorf("%w: ticket %q already has an active merge claim for handoff %q", ErrConflict, ticketID, existingHandoffID)
				}
				return fmt.Errorf("%w: ticket %q merge claim for handoff %q is still held by live pid %d", ErrConflict, ticketID, existingHandoffID, existingOwnerPID)
			}
			// Expired (or unparseable/past-grace) stale claim: reclaim cleanly.
			if _, delErr := tx.ExecContext(ctx, `DELETE FROM handoff_merge_claims WHERE ticket_id = ?`, ticketID); delErr != nil {
				return fmt.Errorf("store: reclaim expired merge claim for %q: %w", ticketID, delErr)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: check merge claim for %q: %w", ticketID, err)
		}

		tkt, err := scanTicket(tx.QueryRowContext(ctx, ticketSelectQuery, ticketID))
		if err != nil {
			return fmt.Errorf("store: load ticket %q: %w", ticketID, err)
		}

		handoffs, err := listHandoffsByTicketTx(ctx, tx, ticketID)
		if err != nil {
			return err
		}
		verdicts, err := listQAVerdictsByTicketTx(ctx, tx, ticketID)
		if err != nil {
			return err
		}
		overrides, err := listCEOOverridesByTicketTx(ctx, tx, ticketID)
		if err != nil {
			return err
		}

		decision, err := selectAndApprove(MergeSnapshot{
			Ticket:    tkt,
			Handoffs:  handoffs,
			Verdicts:  verdicts,
			Overrides: overrides,
		})
		if err != nil {
			return err
		}
		if strings.TrimSpace(decision.HandoffID) == "" || strings.TrimSpace(decision.Actor) == "" {
			return fmt.Errorf("%w: handoff_id and actor are required", ErrInvalidInput)
		}

		var rowTicketID, prevStatus string
		err = tx.QueryRowContext(
			ctx,
			`SELECT ticket_id, status FROM handoffs WHERE id = ?`,
			decision.HandoffID,
		).Scan(&rowTicketID, &prevStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("store: read handoff %q: %w", decision.HandoffID, err)
		}
		if rowTicketID != ticketID {
			return fmt.Errorf("%w: handoff %q belongs to ticket %q, not %q", ErrInvalidInput, decision.HandoffID, rowTicketID, ticketID)
		}
		if prevStatus == "merged" || prevStatus == "superseded" {
			return fmt.Errorf("%w: handoff %q cannot transition from %q to merged", ErrConflict, decision.HandoffID, prevStatus)
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO handoff_merge_claims (
				ticket_id, handoff_id, claim_id, actor, owner_pid, claimed_at, expires_at
			) VALUES (?, ?, ?, ?, ?, ?, ?)
		`, ticketID, decision.HandoffID, claimID, decision.Actor, ownerPID, nowStr, expiresStr); err != nil {
			return fmt.Errorf("store: insert merge claim for %q: %w", ticketID, err)
		}

		claim = MergeClaim{
			TicketID:  ticketID,
			HandoffID: decision.HandoffID,
			ClaimID:   claimID,
			Actor:     decision.Actor,
			OwnerPID:  ownerPID,
			ClaimedAt: now,
			ExpiresAt: expiresAt,
		}
		return nil
	})
	return claim, err
}

// RenewHandoffMergeClaim extends expires_at for an active owned merge claim in
// a short BEGIN IMMEDIATE transaction. Returns ErrConflict if the claim no
// longer exists, belongs to a different claimID, or has already expired.
func (s *Store) RenewHandoffMergeClaim(
	ctx context.Context,
	ticketID, handoffID, claimID string,
	leaseTTL time.Duration,
) (time.Time, error) {
	if strings.TrimSpace(ticketID) == "" || strings.TrimSpace(handoffID) == "" || strings.TrimSpace(claimID) == "" {
		return time.Time{}, fmt.Errorf("%w: ticket_id, handoff_id, and claim_id are required", ErrInvalidInput)
	}
	if leaseTTL <= 0 {
		return time.Time{}, fmt.Errorf("%w: leaseTTL must be positive", ErrInvalidInput)
	}

	var newExpires time.Time
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		now := s.now().UTC()
		nowStr := formatTime(now)
		newExpires = now.Add(leaseTTL)
		newExpiresStr := formatTime(newExpires)

		res, err := tx.ExecContext(
			ctx,
			`UPDATE handoff_merge_claims
			 SET expires_at = ?
			 WHERE ticket_id = ? AND handoff_id = ? AND claim_id = ? AND expires_at > ?`,
			newExpiresStr, ticketID, handoffID, claimID, nowStr,
		)
		if err != nil {
			return fmt.Errorf("store: renew merge claim %q for %q: %w", claimID, ticketID, err)
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return fmt.Errorf("%w: merge claim %q for ticket %q handoff %q is no longer active", ErrConflict, claimID, ticketID, handoffID)
		}
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	return newExpires, nil
}

// ReleaseHandoffMergeClaim releases an owned merge claim on error or cancellation.
// Only the matching (ticket_id, handoff_id, claim_id) row is deleted.
func (s *Store) ReleaseHandoffMergeClaim(ctx context.Context, ticketID, handoffID, claimID string) error {
	if strings.TrimSpace(ticketID) == "" || strings.TrimSpace(handoffID) == "" || strings.TrimSpace(claimID) == "" {
		return fmt.Errorf("%w: ticket_id, handoff_id, and claim_id are required", ErrInvalidInput)
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(
			ctx,
			`DELETE FROM handoff_merge_claims WHERE ticket_id = ? AND handoff_id = ? AND claim_id = ?`,
			ticketID, handoffID, claimID,
		); err != nil {
			return fmt.Errorf("store: release merge claim %q for %q: %w", claimID, ticketID, err)
		}
		return nil
	})
}

// FinalizeHandoffMerge runs Phase 2 of a two-phase merge in a short BEGIN IMMEDIATE
// SQLite transaction: it verifies the caller still owns claimID, re-verifies no
// conflicting terminal status or post-expiry QA FAIL landed (when requireNoQAFail
// is true), deletes the claim, marks the handoff merged, and appends both
// handoff.status_changed and merge.completed events atomically.
func (s *Store) FinalizeHandoffMerge(
	ctx context.Context,
	ticketID, handoffID, claimID, actor string,
	requireNoQAFail bool,
	mergePayload any,
) (Event, error) {
	if strings.TrimSpace(ticketID) == "" || strings.TrimSpace(handoffID) == "" ||
		strings.TrimSpace(claimID) == "" || strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: ticket_id, handoff_id, claim_id, and actor are required", ErrInvalidInput)
	}

	var mergeEv Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		nowStr := formatTime(s.now().UTC())
		var foundClaimID string
		err := tx.QueryRowContext(
			ctx,
			`SELECT claim_id FROM handoff_merge_claims WHERE ticket_id = ? AND handoff_id = ?`,
			ticketID, handoffID,
		).Scan(&foundClaimID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && foundClaimID != claimID) {
			return fmt.Errorf("%w: merge claim %q for ticket %q handoff %q is no longer active", ErrConflict, claimID, ticketID, handoffID)
		}
		if err != nil {
			return fmt.Errorf("store: verify merge claim %q: %w", claimID, err)
		}

		var rowTicketID, prevStatus, headSHA string
		err = tx.QueryRowContext(
			ctx,
			`SELECT ticket_id, status, head_sha FROM handoffs WHERE id = ?`,
			handoffID,
		).Scan(&rowTicketID, &prevStatus, &headSHA)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("store: read handoff %q: %w", handoffID, err)
		}
		if rowTicketID != ticketID {
			return fmt.Errorf("%w: handoff %q belongs to ticket %q, not %q", ErrInvalidInput, handoffID, rowTicketID, ticketID)
		}
		if prevStatus == "merged" || prevStatus == "superseded" {
			return fmt.Errorf("%w: handoff %q cannot transition from %q to merged", ErrConflict, handoffID, prevStatus)
		}
		if requireNoQAFail {
			if prevStatus == "qa_failed" {
				return fmt.Errorf("%w: handoff %q was marked qa_failed before merge finalization", ErrConflict, handoffID)
			}
			var failCount int
			if err := tx.QueryRowContext(
				ctx,
				`SELECT COUNT(*) FROM qa_verdicts WHERE handoff_id = ? AND head_sha = ? AND verdict = 'FAIL'`,
				handoffID, headSHA,
			).Scan(&failCount); err != nil {
				return fmt.Errorf("store: verify QA fail verdicts for %q: %w", handoffID, err)
			}
			if failCount > 0 {
				return fmt.Errorf("%w: handoff %q has a QA FAIL verdict at %s", ErrConflict, handoffID, headSHA)
			}
		}

		if _, err := tx.ExecContext(
			ctx,
			`DELETE FROM handoff_merge_claims WHERE ticket_id = ? AND handoff_id = ? AND claim_id = ?`,
			ticketID, handoffID, claimID,
		); err != nil {
			return fmt.Errorf("store: delete merge claim %q: %w", claimID, err)
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE handoffs SET status = 'merged', updated_at = ? WHERE id = ?`,
			nowStr, handoffID,
		); err != nil {
			return fmt.Errorf("store: mark handoff %q merged: %w", handoffID, err)
		}
		if _, err := s.appendEventTx(ctx, tx, "handoff.status_changed", "handoff", handoffID, actor, map[string]string{
			"handoff_id":  handoffID,
			"from_status": prevStatus,
			"to_status":   "merged",
		}); err != nil {
			return err
		}
		mergeEv, err = s.appendEventTx(ctx, tx, "merge.completed", "ticket", ticketID, actor, mergePayload)
		return err
	})
	return mergeEv, err
}

// RollbackHandoffManifest executes fn while holding the SQLite write lock only
// if the handoff row identified by handoffID did not commit. This prevents a
// failed Submit rollback from overwriting or removing a newer submission's
// manifest written by another Service instance.
func (s *Store) RollbackHandoffManifest(ctx context.Context, handoffID string, fn func() error) (bool, error) {
	if strings.TrimSpace(handoffID) == "" || fn == nil {
		return false, fmt.Errorf("%w: handoff_id and fn are required", ErrInvalidInput)
	}
	var rolledBack bool
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var existing string
		qErr := tx.QueryRowContext(ctx, `SELECT id FROM handoffs WHERE id = ?`, handoffID).Scan(&existing)
		if qErr == nil {
			return nil
		}
		if !errors.Is(qErr, sql.ErrNoRows) {
			return fmt.Errorf("store: check handoff %q before manifest rollback: %w", handoffID, qErr)
		}
		rolledBack = true
		return fn()
	})
	return rolledBack, err
}

func listHandoffsByTicketTx(ctx context.Context, tx *sql.Tx, ticketID string) ([]Handoff, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, ticket_id, seat_id, base_git_sha, head_sha, spec_version,
		       qa_check_cmd, staged_artifact_or_url, diff_stat, handoff_path,
		       status, created_at, updated_at
		FROM handoffs WHERE ticket_id = ? ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("store: list handoffs for %q: %w", ticketID, err)
	}
	defer rows.Close()

	out := make([]Handoff, 0)
	for rows.Next() {
		h, err := scanHandoff(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func listQAVerdictsByTicketTx(ctx context.Context, tx *sql.Tx, ticketID string) ([]QAVerdict, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, handoff_id, ticket_id, head_sha, verdict,
		       reviewer_seat_id, summary, evidence_json, created_at
		FROM qa_verdicts WHERE ticket_id = ? ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("store: list qa verdicts for %q: %w", ticketID, err)
	}
	defer rows.Close()

	out := make([]QAVerdict, 0)
	for rows.Next() {
		var (
			v           QAVerdict
			evidenceStr string
			createdStr  string
		)
		if err := rows.Scan(
			&v.ID, &v.HandoffID, &v.TicketID, &v.HeadSHA, &v.Verdict,
			&v.ReviewerSeatID, &v.Summary, &evidenceStr, &createdStr,
		); err != nil {
			return nil, fmt.Errorf("store: scan qa verdict: %w", err)
		}
		v.EvidenceJSON = json.RawMessage(evidenceStr)
		if v.CreatedAt, err = parseTime(createdStr); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func listCEOOverridesByTicketTx(ctx context.Context, tx *sql.Tx, ticketID string) ([]CEOOverride, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, ticket_id, handoff_id, head_sha, actor, reason, created_at
		FROM ceo_overrides WHERE ticket_id = ? ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("store: list ceo overrides for %q: %w", ticketID, err)
	}
	defer rows.Close()

	out := make([]CEOOverride, 0)
	for rows.Next() {
		var (
			o          CEOOverride
			handoffID  sql.NullString
			createdStr string
		)
		if err := rows.Scan(&o.ID, &o.TicketID, &handoffID, &o.HeadSHA, &o.Actor, &o.Reason, &createdStr); err != nil {
			return nil, fmt.Errorf("store: scan ceo override: %w", err)
		}
		o.HandoffID = handoffID.String
		if o.CreatedAt, err = parseTime(createdStr); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// CompleteHandoffMerge atomically marks a handoff row as merged and appends
// both handoff.status_changed and merge.completed events in one transaction.
func (s *Store) CompleteHandoffMerge(ctx context.Context, handoffID, ticketID, actor string, mergePayload any) (Event, error) {
	if strings.TrimSpace(handoffID) == "" || strings.TrimSpace(ticketID) == "" {
		return Event{}, fmt.Errorf("%w: handoff_id and ticket_id are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	nowStr := formatTime(s.now().UTC())
	var mergeEv Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if err := s.ensureNoActiveTicketMergeClaimTx(ctx, tx, ticketID, nowStr); err != nil {
			return err
		}
		if err := s.ensureNoActiveHandoffMergeClaimTx(ctx, tx, handoffID, nowStr); err != nil {
			return err
		}

		var rowTicketID, prevStatus string
		err := tx.QueryRowContext(
			ctx,
			`SELECT ticket_id, status FROM handoffs WHERE id = ?`,
			handoffID,
		).Scan(&rowTicketID, &prevStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("store: read handoff %q: %w", handoffID, err)
		}
		if rowTicketID != ticketID {
			return fmt.Errorf("%w: handoff %q belongs to ticket %q, not %q", ErrInvalidInput, handoffID, rowTicketID, ticketID)
		}
		if prevStatus == "merged" || prevStatus == "superseded" {
			return fmt.Errorf("%w: handoff %q cannot transition from %q to merged", ErrConflict, handoffID, prevStatus)
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE handoffs SET status = 'merged', updated_at = ? WHERE id = ?`,
			nowStr, handoffID,
		); err != nil {
			return fmt.Errorf("store: mark handoff %q merged: %w", handoffID, err)
		}
		if _, err := s.appendEventTx(ctx, tx, "handoff.status_changed", "handoff", handoffID, actor, map[string]string{
			"handoff_id":  handoffID,
			"from_status": prevStatus,
			"to_status":   "merged",
		}); err != nil {
			return err
		}
		mergeEv, err = s.appendEventTx(ctx, tx, "merge.completed", "ticket", ticketID, actor, mergePayload)
		return err
	})
	return mergeEv, err
}

// UpdateHandoffStatus updates a handoff's status and logs a handoff.status_changed event in the same transaction.
func (s *Store) UpdateHandoffStatus(ctx context.Context, handoffID, status, actor string) (Event, error) {
	if strings.TrimSpace(handoffID) == "" || strings.TrimSpace(status) == "" {
		return Event{}, fmt.Errorf("%w: handoff_id and status are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	nowStr := formatTime(s.now().UTC())

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if err := s.ensureNoActiveHandoffMergeClaimTx(ctx, tx, handoffID, nowStr); err != nil {
			return err
		}

		var prevStatus string
		err := tx.QueryRowContext(ctx, `SELECT status FROM handoffs WHERE id = ?`, handoffID).Scan(&prevStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("store: read handoff %q: %w", handoffID, err)
		}
		if prevStatus == "merged" {
			return fmt.Errorf("%w: handoff %q is already merged", ErrConflict, handoffID)
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE handoffs SET status = ?, updated_at = ? WHERE id = ?`,
			status, nowStr, handoffID,
		); err != nil {
			return fmt.Errorf("store: update handoff %q: %w", handoffID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "handoff.status_changed", "handoff", handoffID, actor, map[string]string{
			"handoff_id":  handoffID,
			"from_status": prevStatus,
			"to_status":   status,
		})
		return err
	})
	return ev, err
}

// GetHandoff returns one handoff by ID or ErrNotFound.
func (s *Store) GetHandoff(ctx context.Context, id string) (Handoff, error) {
	row := s.readDB.QueryRowContext(ctx, `
		SELECT id, ticket_id, seat_id, base_git_sha, head_sha, spec_version,
		       qa_check_cmd, staged_artifact_or_url, diff_stat, handoff_path,
		       status, created_at, updated_at
		FROM handoffs WHERE id = ?
	`, id)
	return scanHandoff(row)
}

// ListHandoffsByTicket returns all handoffs for a ticket ordered by creation time.
func (s *Store) ListHandoffsByTicket(ctx context.Context, ticketID string) ([]Handoff, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, ticket_id, seat_id, base_git_sha, head_sha, spec_version,
		       qa_check_cmd, staged_artifact_or_url, diff_stat, handoff_path,
		       status, created_at, updated_at
		FROM handoffs WHERE ticket_id = ? ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("store: list handoffs for %q: %w", ticketID, err)
	}
	defer rows.Close()

	out := make([]Handoff, 0)
	for rows.Next() {
		h, err := scanHandoff(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// --- QA Verdicts ---

// RecordQAVerdict inserts a QA verdict and logs a qa.verdict_recorded event in the same transaction.
func (s *Store) RecordQAVerdict(ctx context.Context, verdict QAVerdict, actor string) (Event, error) {
	if strings.TrimSpace(verdict.ID) == "" || strings.TrimSpace(verdict.HandoffID) == "" ||
		strings.TrimSpace(verdict.TicketID) == "" || strings.TrimSpace(verdict.HeadSHA) == "" ||
		strings.TrimSpace(verdict.Verdict) == "" || strings.TrimSpace(verdict.ReviewerSeatID) == "" {
		return Event{}, fmt.Errorf("%w: qa verdict id, handoff_id, ticket_id, head_sha, verdict, and reviewer_seat_id are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	evidenceStr, err := normalizeJSON(verdict.EvidenceJSON, "{}")
	if err != nil {
		return Event{}, err
	}
	verdict.EvidenceJSON = json.RawMessage(evidenceStr)

	now := s.now().UTC()
	nowStr := formatTime(now)
	verdict.CreatedAt = now

	var ev Event
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if err := verifyHandoffMatchTx(ctx, tx, verdict.HandoffID, verdict.TicketID, verdict.HeadSHA); err != nil {
			return err
		}
		if err := s.ensureNoActiveHandoffMergeClaimTx(ctx, tx, verdict.HandoffID, nowStr); err != nil {
			return err
		}
		var hStatus string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM handoffs WHERE id = ?`, verdict.HandoffID).Scan(&hStatus); err != nil {
			return fmt.Errorf("store: read handoff status %q: %w", verdict.HandoffID, err)
		}
		if hStatus == "merged" || hStatus == "superseded" {
			return fmt.Errorf("%w: cannot record QA verdict for handoff %q in terminal status %q", ErrConflict, verdict.HandoffID, hStatus)
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO qa_verdicts (
				id, handoff_id, ticket_id, head_sha, verdict,
				reviewer_seat_id, summary, evidence_json, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			verdict.ID, verdict.HandoffID, verdict.TicketID, verdict.HeadSHA, verdict.Verdict,
			verdict.ReviewerSeatID, verdict.Summary, evidenceStr, formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: record qa verdict %q: %w", verdict.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "qa.verdict_recorded", "qa_verdict", verdict.ID, actor, verdict)
		return err
	})
	return ev, err
}

// ListQAVerdictsByTicket returns all QA verdicts for a ticket ordered by creation time.
func (s *Store) ListQAVerdictsByTicket(ctx context.Context, ticketID string) ([]QAVerdict, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, handoff_id, ticket_id, head_sha, verdict,
		       reviewer_seat_id, summary, evidence_json, created_at
		FROM qa_verdicts WHERE ticket_id = ? ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("store: list qa verdicts for %q: %w", ticketID, err)
	}
	defer rows.Close()

	out := make([]QAVerdict, 0)
	for rows.Next() {
		var (
			v           QAVerdict
			evidenceStr string
			createdStr  string
		)
		if err := rows.Scan(
			&v.ID, &v.HandoffID, &v.TicketID, &v.HeadSHA, &v.Verdict,
			&v.ReviewerSeatID, &v.Summary, &evidenceStr, &createdStr,
		); err != nil {
			return nil, fmt.Errorf("store: scan qa verdict: %w", err)
		}
		v.EvidenceJSON = json.RawMessage(evidenceStr)
		if v.CreatedAt, err = parseTime(createdStr); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// --- CEO Overrides ---

// RecordCEOOverride inserts a CEO override (only allowed for actor == "ceo") and logs ceo.override_recorded in the same transaction.
func (s *Store) RecordCEOOverride(ctx context.Context, override CEOOverride, actor string) (Event, error) {
	if override.Actor != "ceo" || actor != "ceo" {
		return Event{}, ErrCEOOnly
	}
	if strings.TrimSpace(override.ID) == "" || strings.TrimSpace(override.TicketID) == "" ||
		strings.TrimSpace(override.HeadSHA) == "" || strings.TrimSpace(override.Reason) == "" {
		return Event{}, fmt.Errorf("%w: override id, ticket_id, head_sha, and reason are required", ErrInvalidInput)
	}

	now := s.now().UTC()
	override.CreatedAt = now

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if strings.TrimSpace(override.HandoffID) != "" {
			if err := verifyHandoffMatchTx(ctx, tx, override.HandoffID, override.TicketID, override.HeadSHA); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO ceo_overrides (
				id, ticket_id, handoff_id, head_sha, actor, reason, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?)
		`,
			override.ID, override.TicketID, nullableString(override.HandoffID),
			override.HeadSHA, override.Actor, override.Reason, formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: record ceo override %q: %w", override.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "ceo.override_recorded", "ceo_override", override.ID, actor, override)
		return err
	})
	return ev, err
}

func verifyHandoffMatchTx(ctx context.Context, tx *sql.Tx, handoffID, ticketID, headSHA string) error {
	var hTicketID, hHeadSHA string
	err := tx.QueryRowContext(
		ctx,
		`SELECT ticket_id, head_sha FROM handoffs WHERE id = ?`,
		handoffID,
	).Scan(&hTicketID, &hHeadSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: verify handoff %q: %w", handoffID, err)
	}
	if hTicketID != ticketID || hHeadSHA != headSHA {
		return fmt.Errorf(
			"%w: handoff %q targets ticket %q at %q, not %q at %q",
			ErrInvalidInput, handoffID, hTicketID, hHeadSHA, ticketID, headSHA,
		)
	}
	return nil
}

// ListCEOOverridesByTicket returns all CEO overrides for a ticket ordered by creation time.
func (s *Store) ListCEOOverridesByTicket(ctx context.Context, ticketID string) ([]CEOOverride, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, ticket_id, handoff_id, head_sha, actor, reason, created_at
		FROM ceo_overrides WHERE ticket_id = ? ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("store: list ceo overrides for %q: %w", ticketID, err)
	}
	defer rows.Close()

	out := make([]CEOOverride, 0)
	for rows.Next() {
		var (
			o          CEOOverride
			handoffID  sql.NullString
			createdStr string
		)
		if err := rows.Scan(&o.ID, &o.TicketID, &handoffID, &o.HeadSHA, &o.Actor, &o.Reason, &createdStr); err != nil {
			return nil, fmt.Errorf("store: scan ceo override: %w", err)
		}
		o.HandoffID = handoffID.String
		if o.CreatedAt, err = parseTime(createdStr); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// --- Audits ---

// CreateAudit inserts an audit record and logs an audit.recorded event in the same transaction.
func (s *Store) CreateAudit(ctx context.Context, audit Audit, actor string) (Event, error) {
	if strings.TrimSpace(audit.ID) == "" || strings.TrimSpace(audit.TriggerKind) == "" ||
		strings.TrimSpace(audit.Stage) == "" || strings.TrimSpace(audit.AuditorRole) == "" {
		return Event{}, fmt.Errorf("%w: audit id, trigger_kind, stage, and auditor_role are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	reportStr, err := normalizeJSON(audit.ReportJSON, "{}")
	if err != nil {
		return Event{}, err
	}
	dissentStr, err := normalizeJSON(audit.DissentJSON, "[]")
	if err != nil {
		return Event{}, err
	}
	audit.ReportJSON = json.RawMessage(reportStr)
	audit.DissentJSON = json.RawMessage(dissentStr)

	now := s.now().UTC()
	audit.CreatedAt = now

	var ev Event
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO audits (
				id, trigger_kind, stage, target_seat_id, auditor_role, report_hash,
				recommendation, suggested_succession_mode, report_json, dissent_json, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			audit.ID, audit.TriggerKind, audit.Stage, nullableString(audit.TargetSeatID),
			audit.AuditorRole, audit.ReportHash, audit.Recommendation,
			audit.SuggestedSuccessionMode, reportStr, dissentStr, formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: create audit %q: %w", audit.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "audit.recorded", "audit", audit.ID, actor, audit)
		return err
	})
	return ev, err
}

// GetAudit returns one audit by ID or ErrNotFound.
func (s *Store) GetAudit(ctx context.Context, id string) (Audit, error) {
	row := s.readDB.QueryRowContext(ctx, `
		SELECT id, trigger_kind, stage, target_seat_id, auditor_role, report_hash,
		       recommendation, suggested_succession_mode, report_json, dissent_json, created_at
		FROM audits WHERE id = ?
	`, id)
	return scanAudit(row)
}

// ListAudits returns audits ordered by creation time, optionally filtered by target seat.
func (s *Store) ListAudits(ctx context.Context, targetSeatID string) ([]Audit, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(targetSeatID) == "" {
		rows, err = s.readDB.QueryContext(ctx, `
			SELECT id, trigger_kind, stage, target_seat_id, auditor_role, report_hash,
			       recommendation, suggested_succession_mode, report_json, dissent_json, created_at
			FROM audits ORDER BY created_at ASC, id ASC
		`)
	} else {
		rows, err = s.readDB.QueryContext(ctx, `
			SELECT id, trigger_kind, stage, target_seat_id, auditor_role, report_hash,
			       recommendation, suggested_succession_mode, report_json, dissent_json, created_at
			FROM audits WHERE target_seat_id = ? ORDER BY created_at ASC, id ASC
		`, targetSeatID)
	}
	if err != nil {
		return nil, fmt.Errorf("store: list audits: %w", err)
	}
	defer rows.Close()

	out := make([]Audit, 0)
	for rows.Next() {
		a, err := scanAudit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- Successions ---

// RecordSuccession inserts a CEO-approved succession record and logs succession.executed in the same transaction.
func (s *Store) RecordSuccession(ctx context.Context, succession Succession, actor string) (Event, error) {
	if succession.DecisionBy != "ceo" || actor != "ceo" {
		return Event{}, ErrCEOOnly
	}
	if strings.TrimSpace(succession.ID) == "" || strings.TrimSpace(succession.SeatID) == "" ||
		strings.TrimSpace(succession.Mode) == "" {
		return Event{}, fmt.Errorf("%w: succession id, seat_id, and mode are required", ErrInvalidInput)
	}

	foldersStr, err := normalizeJSON(succession.SelectedFoldersJSON, "[]")
	if err != nil {
		return Event{}, err
	}
	succession.SelectedFoldersJSON = json.RawMessage(foldersStr)

	now := s.now().UTC()
	succession.CreatedAt = now

	var ev Event
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO successions (
				id, seat_id, mode, decision_by, old_conversation_id, new_conversation_id,
				archive_path, selected_folders_json, handover_note, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			succession.ID, succession.SeatID, succession.Mode, succession.DecisionBy,
			succession.OldConversationID, succession.NewConversationID, succession.ArchivePath,
			foldersStr, succession.HandoverNote, formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: record succession %q: %w", succession.ID, err)
		}
		ev, err = s.appendEventTx(ctx, tx, "succession.executed", "succession", succession.ID, actor, succession)
		return err
	})
	return ev, err
}

// ListSuccessionsBySeat returns all succession records for a seat ordered by creation time.
func (s *Store) ListSuccessionsBySeat(ctx context.Context, seatID string) ([]Succession, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, seat_id, mode, decision_by, old_conversation_id, new_conversation_id,
		       archive_path, selected_folders_json, handover_note, created_at
		FROM successions WHERE seat_id = ? ORDER BY created_at ASC, id ASC
	`, seatID)
	if err != nil {
		return nil, fmt.Errorf("store: list successions for %q: %w", seatID, err)
	}
	defer rows.Close()

	out := make([]Succession, 0)
	for rows.Next() {
		var (
			sc         Succession
			foldersStr string
			createdStr string
		)
		if err := rows.Scan(
			&sc.ID, &sc.SeatID, &sc.Mode, &sc.DecisionBy, &sc.OldConversationID,
			&sc.NewConversationID, &sc.ArchivePath, &foldersStr, &sc.HandoverNote, &createdStr,
		); err != nil {
			return nil, fmt.Errorf("store: scan succession: %w", err)
		}
		sc.SelectedFoldersJSON = json.RawMessage(foldersStr)
		if sc.CreatedAt, err = parseTime(createdStr); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// --- CEO State ---

// GetCEOState returns the singleton CEO state row (door_open and last_presence_at).
func (s *Store) GetCEOState(ctx context.Context) (CEOState, error) {
	var (
		doorInt         int
		lastPresenceStr string
		updatedAtStr    string
	)
	err := s.readDB.QueryRowContext(ctx, `
		SELECT door_open, last_presence_at, updated_at FROM ceo_state WHERE id = 1
	`).Scan(&doorInt, &lastPresenceStr, &updatedAtStr)
	if errors.Is(err, sql.ErrNoRows) {
		return CEOState{}, ErrNotFound
	}
	if err != nil {
		return CEOState{}, fmt.Errorf("store: get ceo state: %w", err)
	}
	lastPresence, err := parseTime(lastPresenceStr)
	if err != nil {
		return CEOState{}, err
	}
	updatedAt, err := parseTime(updatedAtStr)
	if err != nil {
		return CEOState{}, err
	}
	return CEOState{
		DoorOpen:       doorInt == 1,
		LastPresenceAt: lastPresence,
		UpdatedAt:      updatedAt,
	}, nil
}

// UpdateCEOState updates both door_open and last_presence_at and logs ceo.state_updated in the same transaction.
func (s *Store) UpdateCEOState(ctx context.Context, doorOpen bool, lastPresenceAt time.Time, actor string) (Event, error) {
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	now := s.now().UTC()
	if lastPresenceAt.IsZero() {
		lastPresenceAt = now
	}
	doorInt := 0
	if doorOpen {
		doorInt = 1
	}

	state := CEOState{
		DoorOpen:       doorOpen,
		LastPresenceAt: lastPresenceAt.UTC(),
		UpdatedAt:      now,
	}

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO ceo_state (id, door_open, last_presence_at, updated_at)
			VALUES (1, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				door_open        = excluded.door_open,
				last_presence_at = excluded.last_presence_at,
				updated_at       = excluded.updated_at
		`, doorInt, formatTime(state.LastPresenceAt), formatTime(now))
		if err != nil {
			return fmt.Errorf("store: update ceo state: %w", err)
		}
		ev, err = s.appendEventTx(ctx, tx, "ceo.state_updated", "ceo_state", "1", actor, state)
		return err
	})
	return ev, err
}

// SetCEODoor updates door_open while keeping last_presence_at unchanged, logging ceo.door_changed in the same transaction.
func (s *Store) SetCEODoor(ctx context.Context, doorOpen bool, actor string) (Event, error) {
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	now := s.now().UTC()
	doorInt := 0
	if doorOpen {
		doorInt = 1
	}

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`UPDATE ceo_state SET door_open = ?, updated_at = ? WHERE id = 1`,
			doorInt, formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: set ceo door: %w", err)
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return ErrNotFound
		}
		ev, err = s.appendEventTx(ctx, tx, "ceo.door_changed", "ceo_state", "1", actor, map[string]bool{
			"door_open": doorOpen,
		})
		return err
	})
	return ev, err
}

// TouchCEOPresence updates last_presence_at while keeping door_open unchanged, logging ceo.presence_updated in the same transaction.
func (s *Store) TouchCEOPresence(ctx context.Context, at time.Time, actor string) (Event, error) {
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	now := s.now().UTC()
	if at.IsZero() {
		at = now
	}
	at = at.UTC()

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`UPDATE ceo_state SET last_presence_at = ?, updated_at = ? WHERE id = 1`,
			formatTime(at), formatTime(now),
		)
		if err != nil {
			return fmt.Errorf("store: touch ceo presence: %w", err)
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return ErrNotFound
		}
		ev, err = s.appendEventTx(ctx, tx, "ceo.presence_updated", "ceo_state", "1", actor, map[string]string{
			"last_presence_at": formatTime(at),
		})
		return err
	})
	return ev, err
}

// --- Event Log ---

// AppendEvent appends a standalone immutable event row inside a transaction.
func (s *Store) AppendEvent(ctx context.Context, eventType, entityType, entityID, actor string, payload any) (Event, error) {
	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		ev, txErr = s.appendEventTx(ctx, tx, eventType, entityType, entityID, actor, payload)
		return txErr
	})
	return ev, err
}

// EventsSince returns events in ascending sequence order starting after a
// sequence number or strictly after a timestamp. Used for away-staging and
// WebSocket catch-up. Use Seq for paging and replay checkpoints; Since is an
// approximate filter and cannot be combined with Limit > 0.
func (s *Store) EventsSince(ctx context.Context, cursor EventCursor) ([]Event, error) {
	if cursor.Seq < 0 || cursor.Limit < 0 {
		return nil, fmt.Errorf("%w: seq and limit must be non-negative", ErrInvalidInput)
	}
	if cursor.Seq > 0 && !cursor.Since.IsZero() {
		return nil, fmt.Errorf("%w: specify either Seq or Since, not both", ErrInvalidInput)
	}
	if !cursor.Since.IsZero() && cursor.Limit > 0 {
		return nil, fmt.Errorf("%w: Since cannot be combined with Limit; page using Seq instead", ErrInvalidInput)
	}

	var (
		query strings.Builder
		args  []any
	)
	query.WriteString(`SELECT seq, event_type, entity_type, entity_id, actor, payload, created_at FROM events`)
	switch {
	case cursor.Seq > 0:
		query.WriteString(` WHERE seq > ?`)
		args = append(args, cursor.Seq)
	case !cursor.Since.IsZero():
		query.WriteString(` WHERE created_at > ?`)
		args = append(args, formatTime(cursor.Since))
	}
	query.WriteString(` ORDER BY seq ASC`)
	if cursor.Limit > 0 {
		query.WriteString(` LIMIT ?`)
		args = append(args, cursor.Limit)
	}

	rows, err := s.readDB.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("store: query events: %w", err)
	}
	defer rows.Close()

	out := make([]Event, 0)
	for rows.Next() {
		var (
			ev         Event
			payloadStr string
			createdStr string
		)
		if err := rows.Scan(
			&ev.Seq, &ev.EventType, &ev.EntityType, &ev.EntityID,
			&ev.Actor, &payloadStr, &createdStr,
		); err != nil {
			return nil, fmt.Errorf("store: scan event: %w", err)
		}
		ev.Payload = json.RawMessage(payloadStr)
		if ev.CreatedAt, err = parseTime(createdStr); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// EventsSinceSeq returns all events with seq > afterSeq in ascending sequence order.
func (s *Store) EventsSinceSeq(ctx context.Context, afterSeq int64) ([]Event, error) {
	return s.EventsSince(ctx, EventCursor{Seq: afterSeq})
}

// EventsSinceTime returns all events created strictly after since in ascending
// sequence order. This filter is approximate because timestamps can tie or shift;
// use EventsSinceSeq with the last processed Event.Seq as a replay checkpoint.
func (s *Store) EventsSinceTime(ctx context.Context, since time.Time) ([]Event, error) {
	return s.EventsSince(ctx, EventCursor{Since: since})
}

// LatestEventSeq returns the latest event sequence number, or 0 if no events exist yet.
func (s *Store) LatestEventSeq(ctx context.Context) (int64, error) {
	var seq sql.NullInt64
	if err := s.readDB.QueryRowContext(ctx, `SELECT MAX(seq) FROM events`).Scan(&seq); err != nil {
		return 0, fmt.Errorf("store: latest event seq: %w", err)
	}
	if !seq.Valid {
		return 0, nil
	}
	return seq.Int64, nil
}

// --- Row scanners ---

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSeat(r rowScanner) (Seat, error) {
	var (
		seat       Seat
		createdStr string
		updatedStr string
	)
	err := r.Scan(
		&seat.ID, &seat.Role, &seat.Department, &seat.Kind, &seat.Model, &seat.Status,
		&seat.DeskPath, &seat.ConversationID, &seat.ActiveTicketID, &createdStr, &updatedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Seat{}, ErrNotFound
	}
	if err != nil {
		return Seat{}, fmt.Errorf("store: scan seat: %w", err)
	}
	if seat.CreatedAt, err = parseTime(createdStr); err != nil {
		return Seat{}, err
	}
	if seat.UpdatedAt, err = parseTime(updatedStr); err != nil {
		return Seat{}, err
	}
	return seat, nil
}

func scanTicket(r rowScanner) (Ticket, error) {
	var (
		tkt        Ticket
		ownerSeat  sql.NullString
		createdStr string
		updatedStr string
	)
	err := r.Scan(
		&tkt.ID, &tkt.Title, &tkt.Description, &tkt.Milestone, &tkt.Department,
		&tkt.Status, &tkt.Priority, &tkt.FastLaneClass, &ownerSeat,
		&tkt.OwnerRole, &tkt.AgyModel, &tkt.EstimatePts, &tkt.WorktreePath,
		&tkt.BaseBranch, &createdStr, &updatedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, ErrNotFound
	}
	if err != nil {
		return Ticket{}, fmt.Errorf("store: scan ticket: %w", err)
	}
	tkt.OwnerSeatID = ownerSeat.String
	if tkt.CreatedAt, err = parseTime(createdStr); err != nil {
		return Ticket{}, err
	}
	if tkt.UpdatedAt, err = parseTime(updatedStr); err != nil {
		return Ticket{}, err
	}
	return tkt, nil
}

func scanBoardCard(r rowScanner) (BoardCard, error) {
	var (
		card       BoardCard
		enteredStr string
		updatedStr string
	)
	err := r.Scan(
		&card.ID, &card.TicketID, &card.ColumnName, &card.Department, &card.OwnerBadge,
		&card.RiskTag, &card.AlertState, &card.Position, &enteredStr, &updatedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return BoardCard{}, ErrNotFound
	}
	if err != nil {
		return BoardCard{}, fmt.Errorf("store: scan board card: %w", err)
	}
	if card.EnteredColumnAt, err = parseTime(enteredStr); err != nil {
		return BoardCard{}, err
	}
	if card.UpdatedAt, err = parseTime(updatedStr); err != nil {
		return BoardCard{}, err
	}
	return card, nil
}

func scanKnock(r rowScanner) (Knock, error) {
	var (
		k           Knock
		ticketID    sql.NullString
		createdStr  string
		resolvedStr sql.NullString
	)
	err := r.Scan(
		&k.ID, &k.SeatID, &k.Category, &k.Status, &k.Summary, &ticketID,
		&k.Cost, &k.ResolutionNote, &k.ResolvedBy, &createdStr, &resolvedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Knock{}, ErrNotFound
	}
	if err != nil {
		return Knock{}, fmt.Errorf("store: scan knock: %w", err)
	}
	k.TicketID = ticketID.String
	if k.CreatedAt, err = parseTime(createdStr); err != nil {
		return Knock{}, err
	}
	if k.ResolvedAt, err = parseOptionalTime(resolvedStr); err != nil {
		return Knock{}, err
	}
	return k, nil
}

func scanHandoff(r rowScanner) (Handoff, error) {
	var (
		h          Handoff
		createdStr string
		updatedStr string
	)
	err := r.Scan(
		&h.ID, &h.TicketID, &h.SeatID, &h.BaseGitSHA, &h.HeadSHA, &h.SpecVersion,
		&h.QACheckCmd, &h.StagedArtifactOrURL, &h.DiffStat, &h.HandoffPath,
		&h.Status, &createdStr, &updatedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if err != nil {
		return Handoff{}, fmt.Errorf("store: scan handoff: %w", err)
	}
	if h.CreatedAt, err = parseTime(createdStr); err != nil {
		return Handoff{}, err
	}
	if h.UpdatedAt, err = parseTime(updatedStr); err != nil {
		return Handoff{}, err
	}
	return h, nil
}

func scanAudit(r rowScanner) (Audit, error) {
	var (
		a            Audit
		targetSeatID sql.NullString
		reportStr    string
		dissentStr   string
		createdStr   string
	)
	err := r.Scan(
		&a.ID, &a.TriggerKind, &a.Stage, &targetSeatID, &a.AuditorRole, &a.ReportHash,
		&a.Recommendation, &a.SuggestedSuccessionMode, &reportStr, &dissentStr, &createdStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Audit{}, ErrNotFound
	}
	if err != nil {
		return Audit{}, fmt.Errorf("store: scan audit: %w", err)
	}
	a.TargetSeatID = targetSeatID.String
	a.ReportJSON = json.RawMessage(reportStr)
	a.DissentJSON = json.RawMessage(dissentStr)
	if a.CreatedAt, err = parseTime(createdStr); err != nil {
		return Audit{}, err
	}
	return a, nil
}
