-- 002_handoff_merge_claims.sql: Short-lived two-phase merge claims so Git
-- merge subprocesses run outside SQLite BEGIN IMMEDIATE transactions while
-- still serializing same-ticket submissions and same-handoff QA verdicts.

CREATE TABLE IF NOT EXISTS handoff_merge_claims (
    ticket_id  TEXT PRIMARY KEY REFERENCES tickets(id) ON DELETE CASCADE,
    handoff_id TEXT NOT NULL UNIQUE REFERENCES handoffs(id) ON DELETE CASCADE,
    claim_id   TEXT NOT NULL,
    actor      TEXT NOT NULL,
    owner_pid  INTEGER NOT NULL DEFAULT 0,
    claimed_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_handoff_merge_claims_expires ON handoff_merge_claims(expires_at);
