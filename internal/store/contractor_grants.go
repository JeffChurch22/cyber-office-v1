package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const contractorGrantSelectCols = `
	id, contractor_id, ticket_id, token_hash, scope_globs_json,
	budget_ceiling_usd, approved_by, status, worktree_path, archive_path,
	knock_id, expires_at, revoked_at, created_at, updated_at
`

// CreateContractorGrant inserts a contractor grant row, activates the contractor
// seat when status is "active", and logs a same-transaction event.
func (s *Store) CreateContractorGrant(ctx context.Context, grant ContractorGrant, actor string) (Event, error) {
	if err := validateContractorGrantInput(&grant, actor); err != nil {
		return Event{}, err
	}

	globsJSON, err := marshalScopeGlobs(grant.ScopeGlobs)
	if err != nil {
		return Event{}, err
	}

	now := s.now().UTC()
	grant.CreatedAt = now
	grant.UpdatedAt = now
	nowStr := formatTime(now)

	expiresStr := ""
	if !grant.ExpiresAt.IsZero() {
		grant.ExpiresAt = grant.ExpiresAt.UTC()
		expiresStr = formatTime(grant.ExpiresAt)
	}

	var ev Event
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if err := requireContractorSeatTx(ctx, tx, grant.ContractorID); err != nil {
			return err
		}
		if grant.Status == ContractorGrantActive {
			if err := s.expireDueGrantsForTicketTx(ctx, tx, grant.TicketID, now, nowStr, actor); err != nil {
				return err
			}
			if err := requireNoActiveGrantForTicketTx(ctx, tx, grant.TicketID); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO contractor_grants (
				id, contractor_id, ticket_id, token_hash, scope_globs_json,
				budget_ceiling_usd, approved_by, status, worktree_path, archive_path,
				knock_id, expires_at, revoked_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			grant.ID, grant.ContractorID, grant.TicketID, nullableString(grant.TokenHash), globsJSON,
			grant.BudgetCeilingUSD, grant.ApprovedBy, grant.Status, grant.WorktreePath, grant.ArchivePath,
			nullableString(grant.KnockID), expiresStr, nullableTime(grant.RevokedAt), nowStr, nowStr,
		); err != nil {
			if grant.Status == ContractorGrantActive && isActiveTicketUniqueErr(err) {
				return fmt.Errorf("%w: ticket %q already has an active contractor grant: %v", ErrConflict, grant.TicketID, err)
			}
			return fmt.Errorf("store: create contractor grant %q: %w", grant.ID, err)
		}

		if grant.Status == ContractorGrantActive {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE seats SET status = 'working', active_ticket_id = ?, updated_at = ? WHERE id = ?`,
				grant.TicketID, nowStr, grant.ContractorID,
			); err != nil {
				return fmt.Errorf("store: activate contractor seat %q: %w", grant.ContractorID, err)
			}
		}

		eventType := "contractor.engaged"
		if grant.Status == ContractorGrantPendingCEO {
			eventType = "contractor.approval_requested"
		}
		ev, err = s.appendEventTx(ctx, tx, eventType, "contractor_grant", grant.ID, actor, grant)
		return err
	})
	return ev, err
}

// CreatePendingContractorGrantWithKnock atomically inserts a pending CEO approval
// knock and a pending_ceo contractor grant row, logging knock.created and
// contractor.approval_requested in the same transaction.
func (s *Store) CreatePendingContractorGrantWithKnock(
	ctx context.Context,
	grant ContractorGrant,
	knock Knock,
	actor string,
) (Event, error) {
	grant.Status = ContractorGrantPendingCEO
	grant.TokenHash = ""
	grant.WorktreePath = ""
	grant.KnockID = knock.ID

	if err := validateContractorGrantInput(&grant, actor); err != nil {
		return Event{}, err
	}
	if strings.TrimSpace(knock.ID) == "" || strings.TrimSpace(knock.SeatID) == "" ||
		strings.TrimSpace(knock.Category) == "" || strings.TrimSpace(knock.Summary) == "" {
		return Event{}, fmt.Errorf("%w: knock id, seat_id, category, and summary are required", ErrInvalidInput)
	}
	if knock.Status == "" {
		knock.Status = "pending"
	}

	globsJSON, err := marshalScopeGlobs(grant.ScopeGlobs)
	if err != nil {
		return Event{}, err
	}

	now := s.now().UTC()
	nowStr := formatTime(now)
	knock.CreatedAt = now
	grant.CreatedAt = now
	grant.UpdatedAt = now

	var ev Event
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if err := requireContractorSeatTx(ctx, tx, grant.ContractorID); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO knocks (
				id, seat_id, category, status, summary, ticket_id,
				cost, resolution_note, resolved_by, created_at, resolved_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			knock.ID, knock.SeatID, knock.Category, knock.Status, knock.Summary,
			nullableString(knock.TicketID), knock.Cost, knock.ResolutionNote,
			knock.ResolvedBy, nowStr, nullableTime(knock.ResolvedAt),
		); err != nil {
			return fmt.Errorf("store: create contractor approval knock %q: %w", knock.ID, err)
		}
		if _, err := s.appendEventTx(ctx, tx, "knock.created", "knock", knock.ID, actor, knock); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO contractor_grants (
				id, contractor_id, ticket_id, token_hash, scope_globs_json,
				budget_ceiling_usd, approved_by, status, worktree_path, archive_path,
				knock_id, expires_at, revoked_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			grant.ID, grant.ContractorID, grant.TicketID, sql.NullString{}, globsJSON,
			grant.BudgetCeilingUSD, grant.ApprovedBy, ContractorGrantPendingCEO, "", "",
			nullableString(grant.KnockID), "", sql.NullString{}, nowStr, nowStr,
		); err != nil {
			return fmt.Errorf("store: create pending contractor grant %q: %w", grant.ID, err)
		}

		ev, err = s.appendEventTx(ctx, tx, "contractor.approval_requested", "contractor_grant", grant.ID, actor, grant)
		return err
	})
	return ev, err
}

// ActivatePendingContractorGrant transitions a pending_ceo grant to active,
// resolves its linked CEO knock as waved_in, activates the contractor seat,
// and logs knock.resolved + contractor.engaged in the same transaction.
// Only actor == "ceo" is allowed.
func (s *Store) ActivatePendingContractorGrant(
	ctx context.Context,
	grantID, tokenHash, worktreePath string,
	expiresAt time.Time,
	actor string,
) (ContractorGrant, Event, error) {
	if actor != "ceo" {
		return ContractorGrant{}, Event{}, ErrCEOOnly
	}
	if strings.TrimSpace(grantID) == "" || strings.TrimSpace(tokenHash) == "" ||
		strings.TrimSpace(worktreePath) == "" || expiresAt.IsZero() {
		return ContractorGrant{}, Event{}, fmt.Errorf("%w: grant_id, token_hash, worktree_path, and expires_at are required", ErrInvalidInput)
	}

	now := s.now().UTC()
	nowStr := formatTime(now)
	expiresAt = expiresAt.UTC()
	expiresStr := formatTime(expiresAt)

	var (
		updated ContractorGrant
		ev      Event
	)
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		existing, err := scanContractorGrant(tx.QueryRowContext(
			ctx,
			`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE id = ?`,
			grantID,
		))
		if err != nil {
			return err
		}
		if existing.Status == ContractorGrantActive {
			return fmt.Errorf("%w: grant %q is already active for ticket %q", ErrConflict, grantID, existing.TicketID)
		}
		if existing.Status != ContractorGrantPendingCEO {
			return fmt.Errorf("%w: grant %q is in status %q, want %q", ErrInvalidInput, grantID, existing.Status, ContractorGrantPendingCEO)
		}
		if err := requireContractorSeatTx(ctx, tx, existing.ContractorID); err != nil {
			return err
		}
		if err := s.expireDueGrantsForTicketTx(ctx, tx, existing.TicketID, now, nowStr, actor); err != nil {
			return err
		}
		if err := requireNoActiveGrantForTicketTx(ctx, tx, existing.TicketID); err != nil {
			return err
		}

		if existing.KnockID != "" {
			var knockStatus string
			kErr := tx.QueryRowContext(ctx, `SELECT status FROM knocks WHERE id = ?`, existing.KnockID).Scan(&knockStatus)
			if errors.Is(kErr, sql.ErrNoRows) {
				return fmt.Errorf("%w: linked knock %q not found", ErrInvalidInput, existing.KnockID)
			}
			if kErr != nil {
				return fmt.Errorf("store: inspect knock %q: %w", existing.KnockID, kErr)
			}
			if knockStatus != "pending" {
				return fmt.Errorf("%w: linked knock %q is in status %q, want pending", ErrInvalidInput, existing.KnockID, knockStatus)
			}
			res, err := tx.ExecContext(
				ctx,
				`UPDATE knocks SET status = 'waved_in', resolution_note = 'CEO approved contractor engagement', resolved_by = 'ceo', resolved_at = ? WHERE id = ? AND status = 'pending'`,
				nowStr, existing.KnockID,
			)
			if err != nil {
				return fmt.Errorf("store: resolve knock %q: %w", existing.KnockID, err)
			}
			if rows, _ := res.RowsAffected(); rows > 0 {
				if _, err := s.appendEventTx(ctx, tx, "knock.resolved", "knock", existing.KnockID, "ceo", map[string]string{
					"knock_id":        existing.KnockID,
					"status":          "waved_in",
					"resolution_note": "CEO approved contractor engagement",
					"resolved_by":     "ceo",
				}); err != nil {
					return err
				}
			}
		}

		if _, err := tx.ExecContext(ctx, `
			UPDATE contractor_grants
			SET token_hash = ?, approved_by = 'ceo', status = ?, worktree_path = ?,
			    expires_at = ?, updated_at = ?
			WHERE id = ?
		`, tokenHash, ContractorGrantActive, worktreePath, expiresStr, nowStr, grantID); err != nil {
			if isActiveTicketUniqueErr(err) {
				return fmt.Errorf("%w: ticket %q already has an active contractor grant: %v", ErrConflict, existing.TicketID, err)
			}
			return fmt.Errorf("store: activate contractor grant %q: %w", grantID, err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE seats SET status = 'working', active_ticket_id = ?, updated_at = ? WHERE id = ?`,
			existing.TicketID, nowStr, existing.ContractorID,
		); err != nil {
			return fmt.Errorf("store: activate contractor seat %q: %w", existing.ContractorID, err)
		}

		updated, err = scanContractorGrant(tx.QueryRowContext(
			ctx,
			`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE id = ?`,
			grantID,
		))
		if err != nil {
			return err
		}
		ev, err = s.appendEventTx(ctx, tx, "contractor.engaged", "contractor_grant", updated.ID, "ceo", updated)
		return err
	})
	return updated, ev, err
}

// GetContractorGrant returns one contractor grant by ID or ErrNotFound.
func (s *Store) GetContractorGrant(ctx context.Context, id string) (ContractorGrant, error) {
	return scanContractorGrant(s.readDB.QueryRowContext(
		ctx,
		`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE id = ?`,
		id,
	))
}

// GetContractorGrantByTokenHash returns one contractor grant by its SHA-256 token hash or ErrNotFound.
func (s *Store) GetContractorGrantByTokenHash(ctx context.Context, tokenHash string) (ContractorGrant, error) {
	if strings.TrimSpace(tokenHash) == "" {
		return ContractorGrant{}, ErrNotFound
	}
	return scanContractorGrant(s.readDB.QueryRowContext(
		ctx,
		`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE token_hash = ?`,
		tokenHash,
	))
}

// GetActiveContractorGrantByTicket returns the active contractor grant for ticketID or ErrNotFound.
func (s *Store) GetActiveContractorGrantByTicket(ctx context.Context, ticketID string) (ContractorGrant, error) {
	return scanContractorGrant(s.readDB.QueryRowContext(
		ctx,
		`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE ticket_id = ? AND status = ?`,
		ticketID, ContractorGrantActive,
	))
}

// ListContractorGrantsByTicket returns all grants for a ticket ordered by creation time.
func (s *Store) ListContractorGrantsByTicket(ctx context.Context, ticketID string) ([]ContractorGrant, error) {
	rows, err := s.readDB.QueryContext(
		ctx,
		`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`,
		ticketID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list contractor grants for ticket %q: %w", ticketID, err)
	}
	defer rows.Close()
	return scanContractorGrantRows(rows)
}

// ListContractorGrantsByTicketByActivation returns all grants for a ticket
// ordered by true activation sequence (the seq of each grant's
// contractor.engaged event), falling back to creation time and ID for grants
// that were never activated.
func (s *Store) ListContractorGrantsByTicketByActivation(ctx context.Context, ticketID string) ([]ContractorGrant, error) {
	rows, err := s.readDB.QueryContext(
		ctx,
		`SELECT `+contractorGrantSelectCols+` FROM contractor_grants
		 WHERE ticket_id = ?
		 ORDER BY COALESCE((
			 SELECT MAX(e.seq) FROM events e
			 WHERE e.event_type = 'contractor.engaged'
			   AND e.entity_type = 'contractor_grant'
			   AND e.entity_id = contractor_grants.id
		 ), 0) ASC, created_at ASC, id ASC`,
		ticketID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list contractor grants by activation for ticket %q: %w", ticketID, err)
	}
	defer rows.Close()
	return scanContractorGrantRows(rows)
}

// ListContractorGrantsByContractor returns all grants for a contractor seat ordered by creation time.
func (s *Store) ListContractorGrantsByContractor(ctx context.Context, contractorID string) ([]ContractorGrant, error) {
	rows, err := s.readDB.QueryContext(
		ctx,
		`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE contractor_id = ? ORDER BY created_at ASC, id ASC`,
		contractorID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list contractor grants for contractor %q: %w", contractorID, err)
	}
	defer rows.Close()
	return scanContractorGrantRows(rows)
}

// RevokeContractorGrantsForTicket immediately marks all active and pending_ceo
// grants for ticketID as revoked, reconciles affected contractor seats (keeping
// them working on any remaining active grant, or resetting to idle when none
// remain) while preserving profile info, resolves pending approval knocks for
// the closed ticket, and appends a contractor.grant_revoked event in the same
// transaction. Returns ErrNotFound if no active or pending grants exist for
// ticketID.
func (s *Store) RevokeContractorGrantsForTicket(ctx context.Context, ticketID, actor string) ([]ContractorGrant, error) {
	if strings.TrimSpace(ticketID) == "" {
		return nil, fmt.Errorf("%w: ticket_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return nil, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := s.now().UTC()
	nowStr := formatTime(now)

	var revoked []ContractorGrant
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(
			ctx,
			`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE ticket_id = ? AND status IN (?, ?) ORDER BY created_at ASC, id ASC`,
			ticketID, ContractorGrantActive, ContractorGrantPendingCEO,
		)
		if err != nil {
			return fmt.Errorf("store: query grants to revoke for %q: %w", ticketID, err)
		}
		grants, err := scanContractorGrantRows(rows)
		_ = rows.Close()
		if err != nil {
			return err
		}
		if len(grants) == 0 {
			return ErrNotFound
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE contractor_grants SET status = ?, revoked_at = ?, updated_at = ? WHERE ticket_id = ? AND status IN (?, ?)`,
			ContractorGrantRevoked, nowStr, nowStr, ticketID, ContractorGrantActive, ContractorGrantPendingCEO,
		); err != nil {
			return fmt.Errorf("store: revoke contractor grants for %q: %w", ticketID, err)
		}

		seenContractors := make(map[string]bool, len(grants))
		grantIDs := make([]string, 0, len(grants))
		contractorIDs := make([]string, 0, len(grants))
		for i := range grants {
			grants[i].Status = ContractorGrantRevoked
			t := now
			grants[i].RevokedAt = &t
			grants[i].UpdatedAt = now
			grantIDs = append(grantIDs, grants[i].ID)

			if !seenContractors[grants[i].ContractorID] {
				seenContractors[grants[i].ContractorID] = true
				contractorIDs = append(contractorIDs, grants[i].ContractorID)
				if err := syncContractorSeatStatusTx(ctx, tx, grants[i].ContractorID, nowStr); err != nil {
					return err
				}
			}

			if grants[i].KnockID != "" {
				res, err := tx.ExecContext(
					ctx,
					`UPDATE knocks SET status = 'resolved', resolution_note = 'ticket closed before ceo approval', resolved_by = ?, resolved_at = ? WHERE id = ? AND status = 'pending'`,
					actor, nowStr, grants[i].KnockID,
				)
				if err != nil {
					return fmt.Errorf("store: close pending knock %q: %w", grants[i].KnockID, err)
				}
				if affected, _ := res.RowsAffected(); affected > 0 {
					if _, err := s.appendEventTx(ctx, tx, "knock.resolved", "knock", grants[i].KnockID, actor, map[string]string{
						"knock_id":        grants[i].KnockID,
						"status":          "resolved",
						"resolution_note": "ticket closed before ceo approval",
						"resolved_by":     actor,
					}); err != nil {
						return err
					}
				}
			}
		}

		if _, err := s.appendEventTx(ctx, tx, "contractor.grant_revoked", "ticket", ticketID, actor, map[string]any{
			"ticket_id":      ticketID,
			"grant_ids":      grantIDs,
			"contractor_ids": contractorIDs,
			"revoked_at":     nowStr,
		}); err != nil {
			return err
		}

		revoked = grants
		return nil
	})
	return revoked, err
}

// RevokeContractorGrantByID revokes one specific active contractor grant by ID,
// reconciles its contractor seat status against any remaining active grants, and
// logs contractor.grant_revoked in the same transaction. Used to roll back a
// newly committed grant if local worktree preparation fails.
func (s *Store) RevokeContractorGrantByID(ctx context.Context, grantID, actor, reason string) error {
	if strings.TrimSpace(grantID) == "" {
		return fmt.Errorf("%w: grant_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := s.now().UTC()
	nowStr := formatTime(now)

	return s.withTx(ctx, func(tx *sql.Tx) error {
		existing, err := scanContractorGrant(tx.QueryRowContext(
			ctx,
			`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE id = ?`,
			grantID,
		))
		if err != nil {
			return err
		}
		if existing.Status != ContractorGrantActive {
			return ErrNotFound
		}

		updateQuery := `UPDATE contractor_grants SET status = ?, revoked_at = ?, updated_at = ? WHERE id = ? AND status = ?`
		if reason == "worktree_setup_failed" {
			updateQuery = `UPDATE contractor_grants SET status = ?, revoked_at = ?, updated_at = ?, worktree_path = '' WHERE id = ? AND status = ?`
		}
		if _, err := tx.ExecContext(
			ctx,
			updateQuery,
			ContractorGrantRevoked, nowStr, nowStr, grantID, ContractorGrantActive,
		); err != nil {
			return fmt.Errorf("store: revoke contractor grant %q: %w", grantID, err)
		}

		if err := syncContractorSeatStatusTx(ctx, tx, existing.ContractorID, nowStr); err != nil {
			return err
		}

		payload := map[string]any{
			"ticket_id":      existing.TicketID,
			"grant_ids":      []string{grantID},
			"contractor_ids": []string{existing.ContractorID},
			"revoked_at":     nowStr,
		}
		if strings.TrimSpace(reason) != "" {
			payload["reason"] = reason
		}
		_, err = s.appendEventTx(ctx, tx, "contractor.grant_revoked", "ticket", existing.TicketID, actor, payload)
		return err
	})
}

// ExpireContractorGrantByID transitions one active contractor grant to expired
// when its expires_at <= at (defaulting to the store clock when at is zero),
// reconciles its contractor seat status, and appends contractor.grant_expired.
// Returns true if the row transitioned from active to expired.
func (s *Store) ExpireContractorGrantByID(ctx context.Context, grantID string, at time.Time, actor string) (bool, error) {
	if strings.TrimSpace(grantID) == "" {
		return false, fmt.Errorf("%w: grant_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return false, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := at.UTC()
	if at.IsZero() {
		now = s.now().UTC()
	}
	nowStr := formatTime(now)

	transitioned := false
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		existing, err := scanContractorGrant(tx.QueryRowContext(
			ctx,
			`SELECT `+contractorGrantSelectCols+` FROM contractor_grants WHERE id = ?`,
			grantID,
		))
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		}
		if existing.Status != ContractorGrantActive || existing.ExpiresAt.IsZero() || now.Before(existing.ExpiresAt) {
			return nil
		}

		res, err := tx.ExecContext(
			ctx,
			`UPDATE contractor_grants SET status = ?, updated_at = ? WHERE id = ? AND status = ? AND expires_at != '' AND expires_at <= ?`,
			ContractorGrantExpired, nowStr, grantID, ContractorGrantActive, nowStr,
		)
		if err != nil {
			return fmt.Errorf("store: expire contractor grant %q: %w", grantID, err)
		}
		rows, _ := res.RowsAffected()
		if rows == 0 {
			return nil
		}
		transitioned = true

		if err := syncContractorSeatStatusTx(ctx, tx, existing.ContractorID, nowStr); err != nil {
			return err
		}

		_, err = s.appendEventTx(ctx, tx, "contractor.grant_expired", "ticket", existing.TicketID, actor, map[string]any{
			"ticket_id":      existing.TicketID,
			"grant_ids":      []string{existing.ID},
			"contractor_ids": []string{existing.ContractorID},
			"expired_at":     nowStr,
		})
		return err
	})
	return transitioned, err
}

// ExpireDueContractorGrantsForTicket transitions any active grants for ticketID
// whose expires_at <= at (defaulting to the store clock when at is zero) to
// status='expired', frees the active-ticket unique index slot, reconciles
// affected contractor seats, and appends contractor.grant_expired.
func (s *Store) ExpireDueContractorGrantsForTicket(ctx context.Context, ticketID string, at time.Time, actor string) ([]ContractorGrant, error) {
	if strings.TrimSpace(ticketID) == "" {
		return nil, fmt.Errorf("%w: ticket_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return nil, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := at.UTC()
	if at.IsZero() {
		now = s.now().UTC()
	}
	nowStr := formatTime(now)

	var expired []ContractorGrant
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		expired, err = s.expireDueGrantsForTicketListTx(ctx, tx, ticketID, now, nowStr, actor)
		return err
	})
	return expired, err
}

func (s *Store) expireDueGrantsForTicketTx(ctx context.Context, tx *sql.Tx, ticketID string, now time.Time, nowStr, actor string) error {
	_, err := s.expireDueGrantsForTicketListTx(ctx, tx, ticketID, now, nowStr, actor)
	return err
}

func (s *Store) expireDueGrantsForTicketListTx(ctx context.Context, tx *sql.Tx, ticketID string, now time.Time, nowStr, actor string) ([]ContractorGrant, error) {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT `+contractorGrantSelectCols+` FROM contractor_grants
		 WHERE ticket_id = ? AND status = ? AND expires_at != '' AND expires_at <= ?
		 ORDER BY created_at ASC, id ASC`,
		ticketID, ContractorGrantActive, nowStr,
	)
	if err != nil {
		return nil, fmt.Errorf("store: query due contractor grants for %q: %w", ticketID, err)
	}
	due, err := scanContractorGrantRows(rows)
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	if len(due) == 0 {
		return nil, nil
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE contractor_grants SET status = ?, updated_at = ?
		 WHERE ticket_id = ? AND status = ? AND expires_at != '' AND expires_at <= ?`,
		ContractorGrantExpired, nowStr, ticketID, ContractorGrantActive, nowStr,
	); err != nil {
		return nil, fmt.Errorf("store: expire due contractor grants for %q: %w", ticketID, err)
	}

	seenContractors := make(map[string]bool, len(due))
	grantIDs := make([]string, 0, len(due))
	contractorIDs := make([]string, 0, len(due))
	for i := range due {
		due[i].Status = ContractorGrantExpired
		due[i].UpdatedAt = now
		grantIDs = append(grantIDs, due[i].ID)
		if !seenContractors[due[i].ContractorID] {
			seenContractors[due[i].ContractorID] = true
			contractorIDs = append(contractorIDs, due[i].ContractorID)
			if err := syncContractorSeatStatusTx(ctx, tx, due[i].ContractorID, nowStr); err != nil {
				return nil, err
			}
		}
	}

	if _, err := s.appendEventTx(ctx, tx, "contractor.grant_expired", "ticket", ticketID, actor, map[string]any{
		"ticket_id":      ticketID,
		"grant_ids":      grantIDs,
		"contractor_ids": contractorIDs,
		"expired_at":     nowStr,
	}); err != nil {
		return nil, err
	}
	return due, nil
}

// ContractorCloseState summarizes prior contractor.access_revoked events for a
// ticket so RevokeOnClose retries can detect missing finalization, distinguish
// a delete-retry from a brand-new leftover worktree, and skip grants rolled
// back by worktree_setup_failed.
type ContractorCloseState struct {
	Finalized       map[string]bool
	WorktreeRemoved map[string]bool
	SetupFailed     map[string]bool
}

// ContractorCloseStateForTicket returns the grant IDs already finalized by a
// clean (cleanup_error-absent) contractor.access_revoked event for ticketID,
// worktree-removed grants (including cleanup-error events that already deleted
// the folder), and grants rolled back due to worktree_setup_failed.
func (s *Store) ContractorCloseStateForTicket(ctx context.Context, ticketID string) (ContractorCloseState, error) {
	if strings.TrimSpace(ticketID) == "" {
		return ContractorCloseState{}, fmt.Errorf("%w: ticket_id is required", ErrInvalidInput)
	}
	state := ContractorCloseState{
		Finalized:       make(map[string]bool),
		WorktreeRemoved: make(map[string]bool),
		SetupFailed:     make(map[string]bool),
	}
	rows, err := s.readDB.QueryContext(
		ctx,
		`SELECT event_type, payload FROM events
		 WHERE event_type IN ('contractor.access_revoked', 'contractor.worktree_removed', 'contractor.grant_revoked')
		   AND entity_type = 'ticket' AND entity_id = ?
		 ORDER BY seq ASC`,
		ticketID,
	)
	if err != nil {
		return state, fmt.Errorf("store: query contractor close state events for %q: %w", ticketID, err)
	}
	defer rows.Close()

	for rows.Next() {
		var eventType, raw string
		if err := rows.Scan(&eventType, &raw); err != nil {
			return state, fmt.Errorf("store: scan contractor close state payload for %q: %w", ticketID, err)
		}
		var payload struct {
			GrantIDs        []string `json:"grant_ids"`
			WorktreeRemoved bool     `json:"worktree_removed"`
			CleanupError    string   `json:"cleanup_error"`
			Reason          string   `json:"reason"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return state, fmt.Errorf("store: decode contractor close state payload for %q: %w", ticketID, err)
		}
		if eventType == "contractor.worktree_removed" {
			for _, gid := range payload.GrantIDs {
				if gid != "" {
					state.WorktreeRemoved[gid] = true
				}
			}
			continue
		}
		if eventType == "contractor.grant_revoked" {
			if payload.Reason == "worktree_setup_failed" {
				for _, gid := range payload.GrantIDs {
					if gid != "" {
						state.SetupFailed[gid] = true
					}
				}
			}
			continue
		}
		hasCleanupErr := strings.TrimSpace(payload.CleanupError) != ""
		for _, gid := range payload.GrantIDs {
			if gid == "" {
				continue
			}
			// Preserve worktree_removed=true even on cleanup-error events (for example
			// when RecordContractorWorktreeRemoved failed after deletion) while leaving
			// the grant unfinalized so a retry still completes cleanly.
			if payload.WorktreeRemoved {
				state.WorktreeRemoved[gid] = true
			}
			if !hasCleanupErr {
				state.Finalized[gid] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return state, fmt.Errorf("store: iterate contractor close state events for %q: %w", ticketID, err)
	}
	return state, nil
}

// RecordContractorWorktreeRemoved durably logs that the contractor worktree for
// ticketID has been removed from disk for the given grantIDs. Recording this
// before contractor.access_revoked lets a retry preserve worktree_removed=true
// if the final revocation event fails to persist.
func (s *Store) RecordContractorWorktreeRemoved(
	ctx context.Context,
	ticketID string,
	grantIDs []string,
	archivePath string,
	actor string,
) error {
	if strings.TrimSpace(ticketID) == "" {
		return fmt.Errorf("%w: ticket_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if len(grantIDs) == 0 {
		return nil
	}
	nowStr := formatTime(s.now().UTC())
	return s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := s.appendEventTx(ctx, tx, "contractor.worktree_removed", "ticket", ticketID, actor, map[string]any{
			"ticket_id":    ticketID,
			"grant_ids":    grantIDs,
			"archive_path": archivePath,
			"removed_at":   nowStr,
		})
		return err
	})
}

// RecordContractorArchivePath persists archivePath on the specific grants that
// own the archived worktree BEFORE the worktree is removed from disk. Only
// grants belonging to ticketID with non-empty worktree_path and empty
// archive_path are updated.
func (s *Store) RecordContractorArchivePath(
	ctx context.Context,
	ticketID string,
	grantIDs []string,
	archivePath string,
) error {
	return s.setContractorArchivePath(ctx, ticketID, grantIDs, archivePath, false)
}

// ReplaceContractorArchivePath updates archivePath on specific worktree-owning
// grants belonging to ticketID even when archive_path was previously set (used
// when a previously recorded archive file vanished from disk and was re-zipped).
func (s *Store) ReplaceContractorArchivePath(
	ctx context.Context,
	ticketID string,
	grantIDs []string,
	archivePath string,
) error {
	return s.setContractorArchivePath(ctx, ticketID, grantIDs, archivePath, true)
}

func (s *Store) setContractorArchivePath(
	ctx context.Context,
	ticketID string,
	grantIDs []string,
	archivePath string,
	replace bool,
) error {
	if strings.TrimSpace(ticketID) == "" {
		return fmt.Errorf("%w: ticket_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(archivePath) == "" {
		return fmt.Errorf("%w: archive_path is required", ErrInvalidInput)
	}
	if len(grantIDs) == 0 {
		return nil
	}
	nowStr := formatTime(s.now().UTC())
	query := `UPDATE contractor_grants SET archive_path = ?, updated_at = ?
		 WHERE id = ? AND ticket_id = ? AND worktree_path != '' AND archive_path = ''`
	if replace {
		query = `UPDATE contractor_grants SET archive_path = ?, updated_at = ?
			 WHERE id = ? AND ticket_id = ? AND worktree_path != ''`
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for _, id := range grantIDs {
			if _, err := tx.ExecContext(ctx, query, archivePath, nowStr, id, ticketID); err != nil {
				return fmt.Errorf("store: record archive path on grant %q: %w", id, err)
			}
		}
		return nil
	})
}

// FinalizeContractorRevocation records the archive path on revoked grants and
// appends the contractor.access_revoked event in the same transaction.
func (s *Store) FinalizeContractorRevocation(
	ctx context.Context,
	ticketID string,
	grantIDs []string,
	contractorIDs []string,
	archivePath string,
	worktreeRemoved bool,
	cleanupErr string,
	actor string,
) (Event, error) {
	return s.FinalizeContractorRevocationWithEvent(
		ctx, ticketID, grantIDs, grantIDs, contractorIDs, archivePath, worktreeRemoved, cleanupErr, actor,
	)
}

// FinalizeContractorRevocationWithEvent separates eventGrantIDs (logged in the
// contractor.access_revoked event) from archiveGrantIDs (the specific
// worktree-owning grants whose archive_path may be updated).
func (s *Store) FinalizeContractorRevocationWithEvent(
	ctx context.Context,
	ticketID string,
	eventGrantIDs []string,
	archiveGrantIDs []string,
	contractorIDs []string,
	archivePath string,
	worktreeRemoved bool,
	cleanupErr string,
	actor string,
) (Event, error) {
	if strings.TrimSpace(ticketID) == "" {
		return Event{}, fmt.Errorf("%w: ticket_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	now := s.now().UTC()
	nowStr := formatTime(now)

	var ev Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if archivePath != "" {
			for _, id := range archiveGrantIDs {
				if _, err := tx.ExecContext(
					ctx,
					`UPDATE contractor_grants SET archive_path = ?, updated_at = ?
					 WHERE id = ? AND ticket_id = ? AND worktree_path != '' AND archive_path = ''`,
					archivePath, nowStr, id, ticketID,
				); err != nil {
					return fmt.Errorf("store: record archive path on grant %q: %w", id, err)
				}
			}
		}

		payload := map[string]any{
			"ticket_id":        ticketID,
			"grant_ids":        eventGrantIDs,
			"contractor_ids":   contractorIDs,
			"archive_path":     archivePath,
			"worktree_removed": worktreeRemoved,
			"revoked_at":       nowStr,
		}
		if cleanupErr != "" {
			payload["cleanup_error"] = cleanupErr
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, "contractor.access_revoked", "ticket", ticketID, actor, payload)
		return err
	})
	return ev, err
}

func validateContractorGrantInput(grant *ContractorGrant, actor string) error {
	if strings.TrimSpace(grant.ID) == "" || strings.TrimSpace(grant.ContractorID) == "" ||
		strings.TrimSpace(grant.TicketID) == "" || strings.TrimSpace(grant.ApprovedBy) == "" {
		return fmt.Errorf("%w: grant id, contractor_id, ticket_id, and approved_by are required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}
	if math.IsNaN(grant.BudgetCeilingUSD) || math.IsInf(grant.BudgetCeilingUSD, 0) || grant.BudgetCeilingUSD < 0 {
		return fmt.Errorf("%w: budget_ceiling_usd must be finite and non-negative", ErrInvalidInput)
	}
	if grant.Status == "" {
		grant.Status = ContractorGrantActive
	}
	switch grant.Status {
	case ContractorGrantActive:
		if strings.TrimSpace(grant.TokenHash) == "" {
			return fmt.Errorf("%w: active contractor grant requires token_hash", ErrInvalidInput)
		}
		if grant.ExpiresAt.IsZero() {
			return fmt.Errorf("%w: active contractor grant requires expires_at", ErrInvalidInput)
		}
		if len(grant.ScopeGlobs) == 0 {
			return fmt.Errorf("%w: active contractor grant requires at least one scope glob", ErrInvalidInput)
		}
	case ContractorGrantPendingCEO:
		if len(grant.ScopeGlobs) == 0 {
			return fmt.Errorf("%w: pending contractor grant requires at least one scope glob", ErrInvalidInput)
		}
	case ContractorGrantRevoked, ContractorGrantExpired:
	default:
		return fmt.Errorf("%w: unknown contractor grant status %q", ErrInvalidInput, grant.Status)
	}
	return nil
}

func requireContractorSeatTx(ctx context.Context, tx *sql.Tx, seatID string) error {
	var kind string
	err := tx.QueryRowContext(ctx, `SELECT kind FROM seats WHERE id = ?`, seatID).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: contractor seat %q", ErrNotFound, seatID)
	}
	if err != nil {
		return fmt.Errorf("store: inspect seat %q: %w", seatID, err)
	}
	if kind != "contractor" {
		return fmt.Errorf("%w: seat %q has kind %q, want contractor", ErrInvalidInput, seatID, kind)
	}
	return nil
}

func requireNoActiveGrantForTicketTx(ctx context.Context, tx *sql.Tx, ticketID string) error {
	var existingID string
	err := tx.QueryRowContext(
		ctx,
		`SELECT id FROM contractor_grants WHERE ticket_id = ? AND status = ? LIMIT 1`,
		ticketID, ContractorGrantActive,
	).Scan(&existingID)
	if err == nil {
		return fmt.Errorf("%w: ticket %q already has active grant %q", ErrConflict, ticketID, existingID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: check active contractor grant for %q: %w", ticketID, err)
	}
	return nil
}

func isActiveTicketUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed: contractor_grants.ticket_id") ||
		strings.Contains(msg, "idx_contractor_grants_active_ticket")
}

// syncContractorSeatStatusTx reconciles a contractor seat's status and
// active_ticket_id with its remaining active contractor_grants rows.
// When at least one active grant remains, the seat stays 'working' pointing at
// the most recent active ticket; otherwise it resets to 'idle' with an empty
// active_ticket_id while preserving all profile fields.
func syncContractorSeatStatusTx(ctx context.Context, tx *sql.Tx, contractorID, nowStr string) error {
	var remainingTicketID string
	err := tx.QueryRowContext(
		ctx,
		`SELECT ticket_id FROM contractor_grants
		 WHERE contractor_id = ? AND status = ? AND (expires_at = '' OR expires_at > ?)
		 ORDER BY created_at DESC, id DESC
		 LIMIT 1`,
		contractorID, ContractorGrantActive, nowStr,
	).Scan(&remainingTicketID)
	if err == nil {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE seats SET status = 'working', active_ticket_id = ?, updated_at = ? WHERE id = ?`,
			remainingTicketID, nowStr, contractorID,
		); err != nil {
			return fmt.Errorf("store: update contractor seat %q to active ticket %q: %w", contractorID, remainingTicketID, err)
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: query remaining active grants for contractor %q: %w", contractorID, err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE seats SET status = 'idle', active_ticket_id = '', updated_at = ? WHERE id = ?`,
		nowStr, contractorID,
	); err != nil {
		return fmt.Errorf("store: reset contractor seat %q to idle: %w", contractorID, err)
	}
	return nil
}

func marshalScopeGlobs(globs []string) (string, error) {
	if globs == nil {
		globs = []string{}
	}
	raw, err := json.Marshal(globs)
	if err != nil {
		return "", fmt.Errorf("%w: marshal scope_globs: %v", ErrInvalidInput, err)
	}
	return string(raw), nil
}

func scanContractorGrant(r rowScanner) (ContractorGrant, error) {
	var (
		g          ContractorGrant
		tokenHash  sql.NullString
		globsJSON  string
		knockID    sql.NullString
		expiresStr string
		revokedStr sql.NullString
		createdStr string
		updatedStr string
	)
	err := r.Scan(
		&g.ID, &g.ContractorID, &g.TicketID, &tokenHash, &globsJSON,
		&g.BudgetCeilingUSD, &g.ApprovedBy, &g.Status, &g.WorktreePath, &g.ArchivePath,
		&knockID, &expiresStr, &revokedStr, &createdStr, &updatedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ContractorGrant{}, ErrNotFound
	}
	if err != nil {
		return ContractorGrant{}, fmt.Errorf("store: scan contractor grant: %w", err)
	}
	if tokenHash.Valid {
		g.TokenHash = tokenHash.String
	}
	if knockID.Valid {
		g.KnockID = knockID.String
	}
	if err := json.Unmarshal([]byte(globsJSON), &g.ScopeGlobs); err != nil {
		return ContractorGrant{}, fmt.Errorf("store: decode scope_globs for grant %q: %w", g.ID, err)
	}
	if strings.TrimSpace(expiresStr) != "" {
		if g.ExpiresAt, err = parseTime(expiresStr); err != nil {
			return ContractorGrant{}, err
		}
	}
	if g.RevokedAt, err = parseOptionalTime(revokedStr); err != nil {
		return ContractorGrant{}, err
	}
	if g.CreatedAt, err = parseTime(createdStr); err != nil {
		return ContractorGrant{}, err
	}
	if g.UpdatedAt, err = parseTime(updatedStr); err != nil {
		return ContractorGrant{}, err
	}
	return g, nil
}

func scanContractorGrantRows(rows *sql.Rows) ([]ContractorGrant, error) {
	out := make([]ContractorGrant, 0)
	for rows.Next() {
		g, err := scanContractorGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
