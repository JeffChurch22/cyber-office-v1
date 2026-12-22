# Cyber Office Runtime State (`.office/`)

This directory holds local runtime state excluded by `.gitignore`:

- `office.db` (+ `-wal` / `-shm` / `-journal`) — SQLite event log and office state store (`CO-007`)
- `desks/` — Permanent agent personal desk territories (`CO-008`)
- `handoff/` — Write-once QA Handoff Tray manifests (`CO-009`)
- `archives/` — Predecessor desk and closed contractor archives (`CO-010`, `CO-011`)
- `runtime/` and `logs/` — Live daemon sockets, PIDs, and logs (`CO-023`)

Do not commit runtime state or SQLite database files.
