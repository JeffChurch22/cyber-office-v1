package store

import (
	"encoding/json"
	"time"
)

// Seat represents a permanent staff desk or a temporary contractor seat.
type Seat struct {
	ID             string    `json:"id"`
	Role           string    `json:"role"`
	Department     string    `json:"department"`
	Kind           string    `json:"kind"` // "permanent" or "contractor"
	Model          string    `json:"model"`
	Status         string    `json:"status"`
	DeskPath       string    `json:"desk_path"`
	ConversationID string    `json:"conversation_id"`
	ActiveTicketID string    `json:"active_ticket_id"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Ticket is the single underlying work record shared by all boards.
type Ticket struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Description   string    `json:"description"`
	Milestone     string    `json:"milestone"`
	Department    string    `json:"department"`
	Status        string    `json:"status"`
	Priority      string    `json:"priority"`
	FastLaneClass string    `json:"fast_lane_class"`
	OwnerSeatID   string    `json:"owner_seat_id,omitempty"`
	OwnerRole     string    `json:"owner_role"`
	AgyModel      string    `json:"agy_model"`
	EstimatePts   int       `json:"estimate_pts"`
	WorktreePath  string    `json:"worktree_path"`
	BaseBranch    string    `json:"base_branch"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// BoardCard tracks how a ticket appears on the Roll-Up, Company, and Department boards.
type BoardCard struct {
	ID              string    `json:"id"`
	TicketID        string    `json:"ticket_id"`
	ColumnName      string    `json:"column_name"`
	Department      string    `json:"department"`
	OwnerBadge      string    `json:"owner_badge"`
	RiskTag         string    `json:"risk_tag"`
	AlertState      string    `json:"alert_state"` // "normal", "aging", "stale_alert", "blocked"
	Position        int       `json:"position"`
	EnteredColumnAt time.Time `json:"entered_column_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Event is an immutable row in the append-only office event log.
type Event struct {
	Seq        int64           `json:"seq"`
	EventType  string          `json:"event_type"`
	EntityType string          `json:"entity_type"`
	EntityID   string          `json:"entity_id"`
	Actor      string          `json:"actor"`
	Payload    json.RawMessage `json:"payload"`
	CreatedAt  time.Time       `json:"created_at"`
}

// EventCursor selects where EventsSince starts reading.
// Set either Seq or Since (not both), or leave both zero to read from the start.
//
// Use Seq for exact replay checkpoints and paging (Seq may be paired with Limit).
// Since is an approximate filter (strictly after Since) and cannot be combined
// with Limit > 0; timestamps can tie or shift on clock changes, so callers must
// advance their checkpoint using Event.Seq.
type EventCursor struct {
	Seq   int64
	Since time.Time
	Limit int
}

// Knock represents a request from an agent to interrupt or escalate to the CEO.
type Knock struct {
	ID             string     `json:"id"`
	SeatID         string     `json:"seat_id"`
	Category       string     `json:"category"` // "normal", "boss_is_problem", "blocked_on_ceo", "big_idea", "safety_ethics"
	Status         string     `json:"status"`   // "pending", "waved_in", "bounced", "invalid", "resolved"
	Summary        string     `json:"summary"`
	TicketID       string     `json:"ticket_id,omitempty"`
	Cost           int        `json:"cost"`
	ResolutionNote string     `json:"resolution_note"`
	ResolvedBy     string     `json:"resolved_by"`
	CreatedAt      time.Time  `json:"created_at"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
}

// KnockLedger stores a seat's knock budget, debt carryover, and bounce count.
type KnockLedger struct {
	SeatID          string     `json:"seat_id"`
	Balance         int        `json:"balance"`
	Debt            int        `json:"debt"`
	BouncedAttempts int        `json:"bounced_attempts"`
	LastRefillAt    time.Time  `json:"last_refill_at"`
	LastBounceAt    *time.Time `json:"last_bounce_at,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// Handoff records a clean branch submission in the Handoff Tray.
type Handoff struct {
	ID                  string    `json:"id"`
	TicketID            string    `json:"ticket_id"`
	SeatID              string    `json:"seat_id"`
	BaseGitSHA          string    `json:"base_git_sha"`
	HeadSHA             string    `json:"head_sha"`
	SpecVersion         string    `json:"spec_version"`
	QACheckCmd          string    `json:"qa_check_cmd"`
	StagedArtifactOrURL string    `json:"staged_artifact_or_url"`
	DiffStat            string    `json:"diff_stat"`
	HandoffPath         string    `json:"handoff_path"`
	Status              string    `json:"status"` // "submitted", "qa_passed", "qa_failed", "merged", "superseded"
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// QAVerdict records a QA PASS or FAIL decision for one exact handoff commit.
type QAVerdict struct {
	ID             string          `json:"id"`
	HandoffID      string          `json:"handoff_id"`
	TicketID       string          `json:"ticket_id"`
	HeadSHA        string          `json:"head_sha"`
	Verdict        string          `json:"verdict"` // "PASS" or "FAIL"
	ReviewerSeatID string          `json:"reviewer_seat_id"`
	Summary        string          `json:"summary"`
	EvidenceJSON   json.RawMessage `json:"evidence_json"`
	CreatedAt      time.Time       `json:"created_at"`
}

// CEOOverride logs an explicit CEO override for a specific ticket commit.
type CEOOverride struct {
	ID        string    `json:"id"`
	TicketID  string    `json:"ticket_id"`
	HandoffID string    `json:"handoff_id,omitempty"`
	HeadSHA   string    `json:"head_sha"`
	Actor     string    `json:"actor"` // must be "ceo"
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// Audit stores an outside audit report (fresh_eyes, returning, or reconciled).
type Audit struct {
	ID                      string          `json:"id"`
	TriggerKind             string          `json:"trigger_kind"` // "scheduled", "summoned", "threshold"
	Stage                   string          `json:"stage"`        // "fresh_eyes", "returning", "reconciled"
	TargetSeatID            string          `json:"target_seat_id,omitempty"`
	AuditorRole             string          `json:"auditor_role"`
	ReportHash              string          `json:"report_hash"`
	Recommendation          string          `json:"recommendation"`            // "", "keep", "coach", "replace"
	SuggestedSuccessionMode string          `json:"suggested_succession_mode"` // "", "inherit", "archive", "selective"
	ReportJSON              json.RawMessage `json:"report_json"`
	DissentJSON             json.RawMessage `json:"dissent_json"`
	CreatedAt               time.Time       `json:"created_at"`
}

// Succession records a CEO-approved replacement of a permanent agent seat.
type Succession struct {
	ID                  string          `json:"id"`
	SeatID              string          `json:"seat_id"`
	Mode                string          `json:"mode"`        // "inherit", "archive", "selective"
	DecisionBy          string          `json:"decision_by"` // must be "ceo"
	OldConversationID   string          `json:"old_conversation_id"`
	NewConversationID   string          `json:"new_conversation_id"`
	ArchivePath         string          `json:"archive_path"`
	SelectedFoldersJSON json.RawMessage `json:"selected_folders_json"`
	HandoverNote        string          `json:"handover_note"`
	CreatedAt           time.Time       `json:"created_at"`
}

// CEOState holds the CEO's office door setting and last presence timestamp.
type CEOState struct {
	DoorOpen       bool      `json:"door_open"`
	LastPresenceAt time.Time `json:"last_presence_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ContractorGrant status values.
const (
	ContractorGrantPendingCEO = "pending_ceo"
	ContractorGrantActive     = "active"
	ContractorGrantRevoked    = "revoked"
	ContractorGrantExpired    = "expired"
)

// ContractorGrant tracks a scoped, time-bounded workspace grant for a contractor seat.
type ContractorGrant struct {
	ID               string     `json:"id"`
	ContractorID     string     `json:"contractor_id"`
	TicketID         string     `json:"ticket_id"`
	TokenHash        string     `json:"-"`
	ScopeGlobs       []string   `json:"scope_globs"`
	BudgetCeilingUSD float64    `json:"budget_ceiling_usd"`
	ApprovedBy       string     `json:"approved_by"`
	Status           string     `json:"status"` // "pending_ceo", "active", "revoked", "expired"
	WorktreePath     string     `json:"worktree_path"`
	ArchivePath      string     `json:"archive_path"`
	KnockID          string     `json:"knock_id,omitempty"`
	ExpiresAt        time.Time  `json:"expires_at"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}
