-- 001_initial.sql: Cyber Office SQLite state schema and append-only event log.

CREATE TABLE IF NOT EXISTS seats (
    id               TEXT PRIMARY KEY,
    role             TEXT NOT NULL,
    department       TEXT NOT NULL DEFAULT '',
    kind             TEXT NOT NULL DEFAULT 'permanent' CHECK (kind IN ('permanent', 'contractor')),
    model            TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'idle',
    desk_path        TEXT NOT NULL DEFAULT '',
    conversation_id  TEXT NOT NULL DEFAULT '',
    active_ticket_id TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tickets (
    id              TEXT PRIMARY KEY,
    title           TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    milestone       TEXT NOT NULL DEFAULT '',
    department      TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'Backlog',
    priority        TEXT NOT NULL DEFAULT 'P1',
    fast_lane_class TEXT NOT NULL DEFAULT 'Standard',
    owner_seat_id   TEXT REFERENCES seats(id) ON DELETE SET NULL,
    owner_role      TEXT NOT NULL DEFAULT '',
    agy_model       TEXT NOT NULL DEFAULT '',
    estimate_pts    INTEGER NOT NULL DEFAULT 0,
    worktree_path   TEXT NOT NULL DEFAULT '',
    base_branch     TEXT NOT NULL DEFAULT 'main',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tickets_status ON tickets(status);
CREATE INDEX IF NOT EXISTS idx_tickets_department ON tickets(department);
CREATE INDEX IF NOT EXISTS idx_tickets_owner_seat ON tickets(owner_seat_id);

CREATE TABLE IF NOT EXISTS board_cards (
    id                TEXT PRIMARY KEY,
    ticket_id         TEXT NOT NULL UNIQUE REFERENCES tickets(id) ON DELETE CASCADE,
    column_name       TEXT NOT NULL DEFAULT 'Backlog',
    department        TEXT NOT NULL DEFAULT '',
    owner_badge       TEXT NOT NULL DEFAULT '',
    risk_tag          TEXT NOT NULL DEFAULT '',
    alert_state       TEXT NOT NULL DEFAULT 'normal' CHECK (alert_state IN ('normal', 'aging', 'stale_alert', 'blocked')),
    position          INTEGER NOT NULL DEFAULT 0,
    entered_column_at TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_board_cards_dept_col ON board_cards(department, column_name, position);
CREATE INDEX IF NOT EXISTS idx_board_cards_alert ON board_cards(alert_state);

CREATE TABLE IF NOT EXISTS events (
    seq         INTEGER PRIMARY KEY AUTOINCREMENT,
    event_type  TEXT NOT NULL,
    entity_type TEXT NOT NULL DEFAULT '',
    entity_id   TEXT NOT NULL DEFAULT '',
    actor       TEXT NOT NULL,
    payload     TEXT NOT NULL,
    created_at  TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_events_created_at ON events(created_at, seq);
CREATE INDEX IF NOT EXISTS idx_events_entity ON events(entity_type, entity_id, seq);

-- Enforce append-only immutability at the database layer.
CREATE TRIGGER IF NOT EXISTS events_no_update
BEFORE UPDATE ON events
BEGIN
    SELECT RAISE(ABORT, 'events table is append-only and immutable');
END;

CREATE TRIGGER IF NOT EXISTS events_no_delete
BEFORE DELETE ON events
BEGIN
    SELECT RAISE(ABORT, 'events table is append-only and immutable');
END;

CREATE TRIGGER IF NOT EXISTS events_no_replace
BEFORE INSERT ON events
WHEN EXISTS (SELECT 1 FROM events WHERE seq = NEW.seq)
BEGIN
    SELECT RAISE(ABORT, 'events table is append-only and immutable');
END;

CREATE TABLE IF NOT EXISTS knocks (
    id              TEXT PRIMARY KEY,
    seat_id         TEXT NOT NULL REFERENCES seats(id) ON DELETE RESTRICT,
    category        TEXT NOT NULL CHECK (category IN ('normal', 'boss_is_problem', 'blocked_on_ceo', 'big_idea', 'safety_ethics')),
    status          TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'waved_in', 'bounced', 'invalid', 'resolved')),
    summary         TEXT NOT NULL,
    ticket_id       TEXT REFERENCES tickets(id) ON DELETE SET NULL,
    cost            INTEGER NOT NULL DEFAULT 0,
    resolution_note TEXT NOT NULL DEFAULT '',
    resolved_by     TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    resolved_at     TEXT
);

CREATE INDEX IF NOT EXISTS idx_knocks_status_created ON knocks(status, created_at);
CREATE INDEX IF NOT EXISTS idx_knocks_seat_created ON knocks(seat_id, created_at);

CREATE TABLE IF NOT EXISTS knock_ledgers (
    seat_id          TEXT PRIMARY KEY REFERENCES seats(id) ON DELETE CASCADE,
    balance          INTEGER NOT NULL DEFAULT 0,
    debt             INTEGER NOT NULL DEFAULT 0,
    bounced_attempts INTEGER NOT NULL DEFAULT 0,
    last_refill_at   TEXT NOT NULL,
    last_bounce_at   TEXT,
    updated_at       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS handoffs (
    id                    TEXT PRIMARY KEY,
    ticket_id             TEXT NOT NULL REFERENCES tickets(id) ON DELETE RESTRICT,
    seat_id               TEXT NOT NULL REFERENCES seats(id) ON DELETE RESTRICT,
    base_git_sha          TEXT NOT NULL,
    head_sha              TEXT NOT NULL,
    spec_version          TEXT NOT NULL DEFAULT '',
    qa_check_cmd          TEXT NOT NULL DEFAULT '',
    staged_artifact_or_url TEXT NOT NULL DEFAULT '',
    diff_stat             TEXT NOT NULL DEFAULT '',
    handoff_path          TEXT NOT NULL DEFAULT '',
    status                TEXT NOT NULL DEFAULT 'submitted' CHECK (status IN ('submitted', 'qa_passed', 'qa_failed', 'merged', 'superseded')),
    created_at            TEXT NOT NULL,
    updated_at            TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_handoffs_ticket_created ON handoffs(ticket_id, created_at);
CREATE INDEX IF NOT EXISTS idx_handoffs_ticket_head ON handoffs(ticket_id, head_sha);

CREATE TABLE IF NOT EXISTS qa_verdicts (
    id               TEXT PRIMARY KEY,
    handoff_id       TEXT NOT NULL REFERENCES handoffs(id) ON DELETE RESTRICT,
    ticket_id        TEXT NOT NULL REFERENCES tickets(id) ON DELETE RESTRICT,
    head_sha         TEXT NOT NULL,
    verdict          TEXT NOT NULL CHECK (verdict IN ('PASS', 'FAIL')),
    reviewer_seat_id TEXT NOT NULL,
    summary          TEXT NOT NULL DEFAULT '',
    evidence_json    TEXT NOT NULL DEFAULT '{}',
    created_at       TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_qa_verdicts_ticket_head ON qa_verdicts(ticket_id, head_sha, created_at);
CREATE INDEX IF NOT EXISTS idx_qa_verdicts_handoff ON qa_verdicts(handoff_id);

CREATE TABLE IF NOT EXISTS ceo_overrides (
    id         TEXT PRIMARY KEY,
    ticket_id  TEXT NOT NULL REFERENCES tickets(id) ON DELETE RESTRICT,
    handoff_id TEXT REFERENCES handoffs(id) ON DELETE SET NULL,
    head_sha   TEXT NOT NULL,
    actor      TEXT NOT NULL CHECK (actor = 'ceo'),
    reason     TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_ceo_overrides_ticket_head ON ceo_overrides(ticket_id, head_sha);

CREATE TABLE IF NOT EXISTS audits (
    id                        TEXT PRIMARY KEY,
    trigger_kind              TEXT NOT NULL CHECK (trigger_kind IN ('scheduled', 'summoned', 'threshold')),
    stage                     TEXT NOT NULL CHECK (stage IN ('fresh_eyes', 'returning', 'reconciled')),
    target_seat_id            TEXT REFERENCES seats(id) ON DELETE SET NULL,
    auditor_role              TEXT NOT NULL,
    report_hash               TEXT NOT NULL DEFAULT '',
    recommendation            TEXT NOT NULL DEFAULT '' CHECK (recommendation IN ('', 'keep', 'coach', 'replace')),
    suggested_succession_mode TEXT NOT NULL DEFAULT '' CHECK (suggested_succession_mode IN ('', 'inherit', 'archive', 'selective')),
    report_json               TEXT NOT NULL DEFAULT '{}',
    dissent_json              TEXT NOT NULL DEFAULT '[]',
    created_at                TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_audits_target_created ON audits(target_seat_id, created_at);
CREATE INDEX IF NOT EXISTS idx_audits_stage_created ON audits(stage, created_at);

CREATE TABLE IF NOT EXISTS successions (
    id                    TEXT PRIMARY KEY,
    seat_id               TEXT NOT NULL REFERENCES seats(id) ON DELETE RESTRICT,
    mode                  TEXT NOT NULL CHECK (mode IN ('inherit', 'archive', 'selective')),
    decision_by           TEXT NOT NULL CHECK (decision_by = 'ceo'),
    old_conversation_id   TEXT NOT NULL DEFAULT '',
    new_conversation_id   TEXT NOT NULL DEFAULT '',
    archive_path          TEXT NOT NULL DEFAULT '',
    selected_folders_json TEXT NOT NULL DEFAULT '[]',
    handover_note         TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_successions_seat_created ON successions(seat_id, created_at);

CREATE TABLE IF NOT EXISTS ceo_state (
    id               INTEGER PRIMARY KEY CHECK (id = 1),
    door_open        INTEGER NOT NULL DEFAULT 1 CHECK (door_open IN (0, 1)),
    last_presence_at TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

INSERT OR IGNORE INTO ceo_state (id, door_open, last_presence_at, updated_at)
VALUES (1, 1, '1970-01-01T00:00:00.000000000Z', '1970-01-01T00:00:00.000000000Z');
