-- 002_contractor_grants.sql: Scoped, time-bounded contractor access grants.

CREATE TABLE IF NOT EXISTS contractor_grants (
    id                 TEXT PRIMARY KEY,
    contractor_id      TEXT NOT NULL REFERENCES seats(id) ON DELETE RESTRICT,
    ticket_id          TEXT NOT NULL REFERENCES tickets(id) ON DELETE RESTRICT,
    token_hash         TEXT UNIQUE,
    scope_globs_json   TEXT NOT NULL DEFAULT '[]',
    budget_ceiling_usd REAL NOT NULL DEFAULT 0 CHECK (budget_ceiling_usd >= 0),
    approved_by        TEXT NOT NULL,
    status             TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('pending_ceo', 'active', 'revoked', 'expired')),
    worktree_path      TEXT NOT NULL DEFAULT '',
    archive_path       TEXT NOT NULL DEFAULT '',
    knock_id           TEXT REFERENCES knocks(id) ON DELETE SET NULL,
    expires_at         TEXT NOT NULL DEFAULT '',
    revoked_at         TEXT,
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_contractor_grants_ticket_status ON contractor_grants(ticket_id, status);
CREATE INDEX IF NOT EXISTS idx_contractor_grants_contractor_status ON contractor_grants(contractor_id, status);
CREATE UNIQUE INDEX IF NOT EXISTS idx_contractor_grants_active_ticket ON contractor_grants(ticket_id) WHERE status = 'active';
