---
id: "VO-004"
title: "Port ACP Interactive Client from kiro-cli acp to agy acp (internal/acp/client.go)"
milestone: "M0"
department: "Platform & Harness"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["internal/acp/client.go"]
depends_on: ["VO-001"]
blocks: ["VO-023", "VO-025"]
---

# VO-004: Port ACP Interactive Client from kiro-cli acp to agy acp (internal/acp/client.go)

**Milestone:** `M0` — Fork Foundation & agy Harness Swap  
**Department:** Platform & Harness  
**Owner Role:** Backend Lead | **Model:** `gemini-4-neon-high` | **Estimate:** 5 pts  
**Status:** `Backlog` | **Priority:** `P0` | **Fast-Lane:** `Architectural`  
**Kairon Basis:** `adapt`

## Summary

Re-target Kairon's existing `coder/acp-go-sdk` client from `kiro-cli acp` to `agy acp`, implement real workspace-bounded file callbacks, and replace hardcoded `autoApprove: true` with a policy-aware permission callback.

## Technical Spec

Update `KiroACPClient.command` (`internal/acp/client.go:159`) to execute `agy acp` (configurable binary path + `--agent` / env). Replace the unimplemented `ReadTextFile` (`client.go:71`) and `WriteTextFile` (`client.go:78`) stubs and flip client capabilities (`client.go:219-220`) once bounded by an injected `PathAuthorizer` interface (rejecting symlink escapes and out-of-territory writes). Replace `autoApprove: true` (`client.go:153`) with an injected `PermissionHandler` so interactive seat sessions route sensitive approvals to the daemon/CEO UI instead of rubber-stamping.

## Kairon Reference Paths

- `internal/acp/client.go`

## Vision Doc Traceability

- Ground-up designed agents, Google tooling (supported ACP wrapper per ToS)
- Dec 21 #5 (FPV desk interaction)
- Dec 21 #6 (View or live takeover)

## Dependencies

- **Depends on:** `VO-001`
- **Blocks:** `VO-023`, `VO-025`

## Acceptance Criteria

- [ ] `command(ctx)` spawns `agy acp` with `kaironbin.Environ()` and never invokes `kiro-cli`.
- [ ] `ReadTextFile` and `WriteTextFile` succeed for authorized paths inside the workspace and reject traversal (`../`) or denied paths via `PathAuthorizer`.
- [ ] `RequestPermission` delegates to the injected `PermissionHandler` and denies by default when no handler is configured.
- [ ] Existing ACP streaming update tests pass against `agy acp` framing.

## QA Handoff Verification

Run `go test -race ./internal/acp/...` covering fake ACP server handshake, bounded `ReadTextFile`/`WriteTextFile` traversal rejection, and permission denial default.
