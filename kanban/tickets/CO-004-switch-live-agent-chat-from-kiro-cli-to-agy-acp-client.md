---
id: "CO-004"
title: "Switch Live Agent Chat from kiro-cli to agy (ACP Client)"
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
depends_on: ["CO-001"]
blocks: ["CO-023", "CO-025"]
---

# CO-004: Switch Live Agent Chat from kiro-cli to agy (ACP Client)

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-001` | **Unblocks:** `CO-023`, `CO-025`

## What we're building

Point the existing interactive chat client (`coder/acp-go-sdk`) at `agy acp` instead of `kiro-cli acp`. Add safe file read/write checks and ask for permission instead of auto-approving everything.

## How it works

Update `KiroACPClient.command` (`internal/acp/client.go:159`) to run `agy acp` with a configurable binary path, `--agent`, and env vars. Replace the stubbed `ReadTextFile` (`client.go:71`) and `WriteTextFile` (`client.go:78`) methods, and turn on their client capabilities (`client.go:219-220`) once an injected `PathAuthorizer` checks every path (blocking symlink escapes and writes outside allowed folders). Replace `autoApprove: true` (`client.go:153`) with an injected `PermissionHandler` so sensitive actions route to the daemon or CEO UI instead of passing automatically.

## Existing code to build on

- `internal/acp/client.go`

## Done when

- [ ] `command(ctx)` starts `agy acp` with `kaironbin.Environ()` and never calls `kiro-cli`.
- [ ] `ReadTextFile` and `WriteTextFile` work inside allowed paths and block `../` escapes or denied paths via `PathAuthorizer`.
- [ ] `RequestPermission` uses the injected `PermissionHandler` and denies by default if none is set.
- [ ] Existing ACP streaming update tests pass with `agy acp` messages.

## How to test

Run `go test -race ./internal/acp/...`. Confirm the fake server handshake, blocked `../` file access, and default deny permission behavior pass.

<details>
<summary>Vision notes</summary>

- Ground-up designed agents, Google tooling (supported ACP wrapper per ToS)
- Dec 21 #5 (FPV desk interaction)
- Dec 21 #6 (View or live takeover)
</details>
