---
id: "CO-002"
title: "Implement agy Headless Inference Backend (internal/inference/agycli.go)"
milestone: "M0"
department: "Platform & Harness"
status: "Backlog"
priority: "P0"
fast_lane_class: "Architectural"
owner_role: "Backend Lead"
agy_model: "gemini-4-neon-high"
estimate_pts: 5
kairon_action: "adapt"
kairon_paths: ["internal/inference/inference.go", "internal/inference/kirocli.go"]
depends_on: ["CO-001"]
blocks: ["CO-003", "CO-005", "CO-006"]
---

# CO-002: Implement agy Headless Inference Backend (internal/inference/agycli.go)

**Owner:** Backend Lead | **Model:** `gemini-4-neon-high` | **Size:** 5 pts  
**Depends on:** `CO-001` | **Unblocks:** `CO-003`, `CO-005`, `CO-006`

## What we're building

Add an unmodified Antigravity CLI (`agy`) headless inference backend alongside the stub backend so Kairon can execute on existing Antigravity plan quota with exact model IDs and reasoning effort levels. Replace token-length heuristics with exact token usage reported by `agy --output-format json`.

## How it works

Register `NameAgyCLI = "agy"` in `internal/inference/inference.go`. Implement `agycli.go` supporting `Available()` (`exec.LookPath("agy")`), `StartupProbe()` (`agy --version`), and `Invoke(ctx, Request)` executing `agy -p <prompt> --output-format json` with optional `--model`, `--effort`, `--agent`, `--json-schema`, and `--conversation`. Extend `Usage` to capture `ThinkingTokens` and `CacheReadTokens` with `Source: UsageReported`. Reuse `setProcessGroup(cmd)` and `WaitDelay` descendant cleanup from `kirocli.go`, map non-SUCCESS `status` fields to typed errors, and fail loudly on unknown model slugs.

## Existing code to build on

- `internal/inference/inference.go`
- `internal/inference/kirocli.go`

## Done when

- [ ] `inference.New(inference.NameAgyCLI)` returns a working backend passing unit tests with a fake `agy` executable.
- [ ] JSON envelope parsing extracts `conversation_id`, `status`, `response`, `structured_output`, `input_tokens`, `output_tokens`, `thinking_tokens`, and `cache_read_tokens` as `UsageReported`.
- [ ] Timeout tests confirm grandchild processes are killed via process-group cancellation + `WaitDelay` without hanging `Wait()`.
- [ ] Invalid `--model` responses return non-nil errors containing the CLI's error string rather than silently falling back.

## How to test

Run `go test -race ./internal/inference/...` covering mock `agy` success, `--json-schema`, invalid model error, and timeout descendant cleanup.

<details>
<summary>Vision notes</summary>

- Ground-up designed agents, Google tooling
- Dec 21 #19 (Tiered delegation — exact model control)
</details>
