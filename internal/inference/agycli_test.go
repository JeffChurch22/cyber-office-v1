//go:build !windows

package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// installFakeAgy places an executable fake `agy` script on a temp PATH and
// returns a directory where the script records argv and pwd.
func installFakeAgy(t *testing.T, mode string) string {
	t.Helper()
	binDir := t.TempDir()
	recDir := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "agy-state")
	origStateDir := agyConversationStateDir
	agyConversationStateDir = stateDir
	t.Cleanup(func() { agyConversationStateDir = origStateDir })

	script := `#!/bin/sh
mode="` + mode + `"
rec="` + recDir + `"

if [ "$1" = "--version" ]; then
  case "$mode" in
    probe_fail)
      echo "agy probe failure" >&2
      exit 1
      ;;
    probe_hang)
      sleep 5 &
      echo $! > "$rec/child.pid"
      sleep 5
      exit 0
      ;;
    *)
      echo "agy 1.5.22-fake"
      exit 0
      ;;
  esac
fi

printf '%s\n' "$@" > "$rec/argv"
pwd > "$rec/pwd"

case "$mode" in
  success)
    cat <<'JSON'
{"conversation_id":"conv-123","status":"SUCCESS","response":"Rebase rewrites history.\n","duration_seconds":1.25,"num_turns":1,"usage":{"input_tokens":10415,"output_tokens":657,"thinking_tokens":616,"cache_read_tokens":8113,"total_tokens":11072}}
JSON
    exit 0
    ;;
  schema)
    cat <<'JSON'
{"conversation_id":"conv-schema","status":"SUCCESS","response":"{\"major\":2,\"minor\":14,\"patch\":3}\n","duration_seconds":0.8,"num_turns":1,"structured_output":{"major":2,"minor":14,"patch":3},"usage":{"input_tokens":500,"output_tokens":42,"thinking_tokens":10,"cache_read_tokens":400,"total_tokens":542}}
JSON
    exit 0
    ;;
  invalid_model)
    cat <<'JSON'
{"conversation_id":"","status":"ERROR","response":"","error":"invalid model selection (--model \"does-not-exist\" --effort \"\"): model does-not-exist is not recognized","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0}}
JSON
    exit 1
    ;;
  status_canceled)
    cat <<'JSON'
{"conversation_id":"conv-cancel","status":"CANCELED","response":"","error":"user canceled","duration_seconds":0.2,"num_turns":1,"usage":{"input_tokens":10,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":10}}
JSON
    exit 0
    ;;
  bad_json)
    echo "not-json-at-all"
    exit 0
    ;;
  orphan)
    sleep 5 &
    echo $! > "$rec/child.pid"
    sleep 5
    exit 0
    ;;
  orphan_after_leader_exit)
    sleep 5 &
    echo $! > "$rec/child.pid"
    exit 0
    ;;
  envelope_then_hang)
    sleep 5 &
    echo $! > "$rec/child.pid"
    cat <<'JSON'
{"conversation_id":"conv-before-timeout","status":"SUCCESS","response":"done before hang","duration_seconds":0.1,"num_turns":1,"usage":{"input_tokens":77,"output_tokens":13,"thinking_tokens":4,"cache_read_tokens":50,"total_tokens":90}}
JSON
    sleep 5
    exit 0
    ;;
  hang)
    sleep 5
    exit 0
    ;;
  leftover)
    sleep 5 &
    echo $! > "$rec/child.pid"
    cat <<'JSON'
{"conversation_id":"conv-leftover","status":"SUCCESS","response":"ok","duration_seconds":0.1,"num_turns":1,"usage":{"input_tokens":100,"output_tokens":5,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":105}}
JSON
    exit 0
    ;;
  multi_turn)
    n=0
    if [ -f "$rec/count" ]; then
      n=$(cat "$rec/count")
    fi
    n=$((n + 1))
    echo "$n" > "$rec/count"
    printf '%s\n' "$@" > "$rec/argv.$n"
    if [ -f "$rec/fail_next" ]; then
      rm -f "$rec/fail_next"
      echo '{"conversation_id":"","status":"ERROR","error":"boom"}'
      exit 1
    fi
    cat <<JSON
{"conversation_id":"conv-turn-0","status":"SUCCESS","response":"reply-$n","duration_seconds":0.1,"num_turns":$n,"usage":{"input_tokens":10,"output_tokens":5,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":15}}
JSON
    exit 0
    ;;
  missing_usage)
    echo '{"conversation_id":"conv-1","status":"SUCCESS","response":"ok","duration_seconds":0.1,"num_turns":1}'
    exit 0
    ;;
  negative_tokens)
    echo '{"conversation_id":"conv-1","status":"SUCCESS","response":"ok","usage":{"input_tokens":-1,"output_tokens":5,"total_tokens":4}}'
    exit 0
    ;;
  inconsistent_total)
    echo '{"conversation_id":"conv-1","status":"SUCCESS","response":"ok","usage":{"input_tokens":10,"output_tokens":5,"total_tokens":999}}'
    exit 0
    ;;
  missing_conv_id)
    echo '{"conversation_id":"","status":"SUCCESS","response":"ok","usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}'
    exit 0
    ;;
  missing_structured)
    echo '{"conversation_id":"conv-1","status":"SUCCESS","response":"ok","usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}'
    exit 0
    ;;
  null_structured)
    echo '{"conversation_id":"conv-1","status":"SUCCESS","response":"ok","structured_output":null,"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}'
    exit 0
    ;;
  *)
    echo "unknown fake agy mode: $mode" >&2
    exit 99
    ;;
esac
`
	path := filepath.Join(binDir, "agy")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return recDir
}

func newAgy(t *testing.T) Backend {
	t.Helper()
	b, err := New(NameAgyCLI)
	if err != nil {
		t.Fatalf("New(NameAgyCLI): %v", err)
	}
	return b
}

func TestAgyCLI_AvailableAndProbe(t *testing.T) {
	installFakeAgy(t, "success")
	b := newAgy(t)
	if err := b.Available(); err != nil {
		t.Fatalf("Available() error = %v", err)
	}
	if d := b.StartupProbe(); d <= 0 {
		t.Errorf("StartupProbe() = %v, want > 0", d)
	}
}

func TestAgyCLI_SuccessAndFlags(t *testing.T) {
	rec := installFakeAgy(t, "success")
	workDir := t.TempDir()
	resp, err := newAgy(t).Invoke(context.Background(), Request{
		Role:         RoleAgent,
		Agent:        "backend-lead",
		Prompt:       "What is rebase?",
		Model:        "gemini-4-neon-high",
		Effort:       "high",
		Conversation: "conv-prev",
		WorkDir:      workDir,
	})
	if err != nil {
		t.Fatalf("Invoke() unexpected error: %v", err)
	}
	if resp.ConversationID != "conv-123" {
		t.Errorf("ConversationID = %q, want %q", resp.ConversationID, "conv-123")
	}
	if resp.Status != "SUCCESS" {
		t.Errorf("Status = %q, want SUCCESS", resp.Status)
	}
	if resp.Text != "Rebase rewrites history.\n" {
		t.Errorf("Text = %q", resp.Text)
	}
	if resp.Usage.Source != UsageReported {
		t.Errorf("Usage.Source = %q, want %q", resp.Usage.Source, UsageReported)
	}
	if resp.Usage.InputTokens != 10415 || resp.Usage.OutputTokens != 657 ||
		resp.Usage.ThinkingTokens != 616 || resp.Usage.CacheReadTokens != 8113 {
		t.Errorf("Usage = %+v, unexpected counts", resp.Usage)
	}

	argvBytes, err := os.ReadFile(filepath.Join(rec, "argv"))
	if err != nil {
		t.Fatalf("read argv: %v", err)
	}
	argv := string(argvBytes)
	for _, want := range []string{
		"-p", "What is rebase?",
		"--output-format", "json",
		"--model", "gemini-4-neon-high",
		"--effort", "high",
		"--agent", "backend-lead",
		"--conversation", "conv-prev",
	} {
		if !strings.Contains(argv, want+"\n") {
			t.Errorf("argv missing %q; got:\n%s", want, argv)
		}
	}

	pwdBytes, err := os.ReadFile(filepath.Join(rec, "pwd"))
	if err != nil {
		t.Fatalf("read pwd: %v", err)
	}
	gotPwd := strings.TrimSpace(string(pwdBytes))
	if gotPwd != workDir {
		t.Errorf("pwd = %q, want %q", gotPwd, workDir)
	}
}

func TestAgyCLI_StructuredOutput(t *testing.T) {
	rec := installFakeAgy(t, "schema")
	resp, err := newAgy(t).Invoke(context.Background(), Request{
		Role:       RoleJudge,
		Agent:      "ignored-for-judge",
		Prompt:     "Parse v2.14.3",
		JSONSchema: `{"type":"object"}`,
	})
	if err != nil {
		t.Fatalf("Invoke() unexpected error: %v", err)
	}
	argvBytes, err := os.ReadFile(filepath.Join(rec, "argv"))
	if err != nil {
		t.Fatalf("read argv: %v", err)
	}
	argv := string(argvBytes)
	for _, want := range []string{"--json-schema", `{"type":"object"}`} {
		if !strings.Contains(argv, want+"\n") {
			t.Errorf("argv missing %q; got:\n%s", want, argv)
		}
	}
	var parsed struct {
		Major int `json:"major"`
		Minor int `json:"minor"`
		Patch int `json:"patch"`
	}
	if err := json.Unmarshal(resp.StructuredOutput, &parsed); err != nil {
		t.Fatalf("unmarshal StructuredOutput (%q): %v", string(resp.StructuredOutput), err)
	}
	if parsed.Major != 2 || parsed.Minor != 14 || parsed.Patch != 3 {
		t.Errorf("parsed = %+v, want 2.14.3", parsed)
	}
}

func TestAgyCLI_InvalidModelFailsLoudly(t *testing.T) {
	installFakeAgy(t, "invalid_model")
	resp, err := newAgy(t).Invoke(context.Background(), Request{
		Role:   RoleAgent,
		Agent:  "backend-lead",
		Prompt: "hi",
		Model:  "does-not-exist",
	})
	if err == nil {
		t.Fatal("expected error for invalid model, got nil")
	}
	var statusErr *AgyStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("expected *AgyStatusError, got %T: %v", err, err)
	}
	if statusErr.Status != "ERROR" || statusErr.ExitCode != 1 {
		t.Errorf("statusErr = %+v, want ERROR exit 1", statusErr)
	}
	if !strings.Contains(err.Error(), "does-not-exist") {
		t.Errorf("error = %q, want model name from CLI error string", err.Error())
	}
	if resp.ExitCode != 1 || resp.Status != "ERROR" {
		t.Errorf("resp = {ExitCode:%d Status:%q}, want 1 / ERROR", resp.ExitCode, resp.Status)
	}
}

func TestAgyCLI_NonSuccessStatusOnExitZero(t *testing.T) {
	installFakeAgy(t, "status_canceled")
	_, err := newAgy(t).Invoke(context.Background(), Request{Role: RoleAgent, Agent: "backend-lead", Prompt: "hi"})
	var statusErr *AgyStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("expected *AgyStatusError, got %T: %v", err, err)
	}
	if statusErr.Status != "CANCELED" || !strings.Contains(statusErr.Message, "user canceled") {
		t.Errorf("unexpected statusErr: %+v", statusErr)
	}
}

func TestAgyCLI_MalformedJSON(t *testing.T) {
	installFakeAgy(t, "bad_json")
	_, err := newAgy(t).Invoke(context.Background(), Request{Role: RoleAgent, Agent: "backend-lead", Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "parse failed") {
		t.Errorf("err = %v, want parse failed", err)
	}
}

func TestAgyCLI_UnsupportedRole(t *testing.T) {
	_, err := newAgy(t).Invoke(context.Background(), Request{Role: "bogus", Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "unsupported role") {
		t.Errorf("err = %v, want unsupported role", err)
	}
}

func assertNoSpawn(t *testing.T, rec string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(rec, "argv")); err == nil {
		t.Fatalf("expected agy not to be spawned, but %s exists", filepath.Join(rec, "argv"))
	}
}

func TestAgyCLI_RejectsToolTrust(t *testing.T) {
	cases := map[string]*ToolTrust{
		"empty_trust_set":     NewToolTrust(nil),
		"populated_trust_set": NewToolTrust([]string{"read", "shell"}),
	}
	for name, trust := range cases {
		t.Run(name, func(t *testing.T) {
			rec := installFakeAgy(t, "success")
			_, err := newAgy(t).Invoke(context.Background(), Request{
				Role:      RoleAgent,
				Agent:     "backend-lead",
				Prompt:    "hi",
				ToolTrust: trust,
			})
			if err == nil {
				t.Fatal("expected error when ToolTrust is non-nil, got nil")
			}
			if !strings.Contains(err.Error(), "#5") && !strings.Contains(err.Error(), "#12") {
				t.Errorf("error = %q, want reference to #5/#12", err.Error())
			}
			assertNoSpawn(t, rec)
		})
	}
}

func TestAgyCLI_RejectsEmptyAgent(t *testing.T) {
	for name, agent := range map[string]string{
		"empty":      "",
		"whitespace": "   ",
	} {
		t.Run(name, func(t *testing.T) {
			rec := installFakeAgy(t, "success")
			_, err := newAgy(t).Invoke(context.Background(), Request{
				Role:   RoleAgent,
				Agent:  agent,
				Prompt: "hi",
			})
			if err == nil {
				t.Fatal("expected error for empty Agent on RoleAgent, got nil")
			}
			assertNoSpawn(t, rec)
		})
	}
}

func TestAgyCLI_RejectsAgentConfigDir(t *testing.T) {
	rec := installFakeAgy(t, "success")
	_, err := newAgy(t).Invoke(context.Background(), Request{
		Role:           RoleAgent,
		Agent:          "backend-lead",
		Prompt:         "hi",
		AgentConfigDir: t.TempDir(),
	})
	if err == nil {
		t.Fatal("expected error for non-empty AgentConfigDir, got nil")
	}
	if !strings.Contains(err.Error(), "#12") {
		t.Errorf("error = %q, want reference to #12", err.Error())
	}
	assertNoSpawn(t, rec)
}

func TestAgyCLI_RejectsOversizedPrompt(t *testing.T) {
	rec := installFakeAgy(t, "success")
	_, err := newAgy(t).Invoke(context.Background(), Request{
		Role:   RoleAgent,
		Agent:  "backend-lead",
		Prompt: strings.Repeat("a", MaxAgyArgvPromptBytes+1),
	})
	if !errors.Is(err, ErrPromptTooLarge) {
		t.Fatalf("errors.Is(err, ErrPromptTooLarge) = false; err = %v", err)
	}
	assertNoSpawn(t, rec)
}

func TestAgyCLI_MultiTurnContinuity(t *testing.T) {
	rec := installFakeAgy(t, "multi_turn")
	b := newAgy(t)
	wd1 := t.TempDir()
	wd2 := t.TempDir()

	// Negative Turn fails loudly.
	if _, err := b.Invoke(context.Background(), Request{
		Role: RoleAgent, Agent: "backend-lead", Prompt: "bad", WorkDir: wd1, Turn: -1,
	}); err == nil {
		t.Fatal("expected error for Turn < 0, got nil")
	}

	// Turn > 0 without prior Turn 0 fails loudly without spawning.
	if _, err := b.Invoke(context.Background(), Request{
		Role: RoleAgent, Agent: "backend-lead", Prompt: "orphan turn", WorkDir: wd1, Turn: 1,
	}); err == nil {
		t.Fatal("expected error for Turn 1 without prior Turn 0, got nil")
	}
	assertNoSpawn(t, rec)

	// Turn 0 succeeds and records conversation ID.
	resp0, err := b.Invoke(context.Background(), Request{
		Role: RoleAgent, Agent: "backend-lead", Prompt: "first", WorkDir: wd1, Turn: 0,
	})
	if err != nil {
		t.Fatalf("Turn 0 error: %v", err)
	}
	if resp0.ConversationID != "conv-turn-0" {
		t.Fatalf("Turn 0 ConversationID = %q, want conv-turn-0", resp0.ConversationID)
	}
	argv1, err := os.ReadFile(filepath.Join(rec, "argv.1"))
	if err != nil {
		t.Fatalf("read argv.1: %v", err)
	}
	if strings.Contains(string(argv1), "--conversation\n") || strings.Contains(string(argv1), "--continue\n") {
		t.Errorf("Turn 0 should not pass --conversation or --continue; got:\n%s", argv1)
	}

	// Separate WorkDir must not inherit wd1's conversation ID.
	if _, err := b.Invoke(context.Background(), Request{
		Role: RoleAgent, Agent: "backend-lead", Prompt: "other wd", WorkDir: wd2, Turn: 1,
	}); err == nil {
		t.Fatal("expected error for Turn 1 on separate WorkDir, got nil")
	}

	// Turn 1 on wd1 resumes conv-turn-0 via --conversation and never --continue.
	if _, err := b.Invoke(context.Background(), Request{
		Role: RoleAgent, Agent: "backend-lead", Prompt: "second", WorkDir: wd1, Turn: 1,
	}); err != nil {
		t.Fatalf("Turn 1 error: %v", err)
	}
	argv2, err := os.ReadFile(filepath.Join(rec, "argv.2"))
	if err != nil {
		t.Fatalf("read argv.2: %v", err)
	}
	if !strings.Contains(string(argv2), "--conversation\nconv-turn-0\n") {
		t.Errorf("Turn 1 missing --conversation conv-turn-0; got:\n%s", argv2)
	}
	if strings.Contains(string(argv2), "--continue\n") {
		t.Errorf("Turn 1 must not use --continue; got:\n%s", argv2)
	}

	// Failed Turn 0 clears any stale stored ID so a later Turn 1 fails loudly.
	if err := os.WriteFile(filepath.Join(rec, "fail_next"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(context.Background(), Request{
		Role: RoleAgent, Agent: "backend-lead", Prompt: "restart", WorkDir: wd1, Turn: 0,
	}); err == nil {
		t.Fatal("expected error from failing Turn 0, got nil")
	}
	if _, err := b.Invoke(context.Background(), Request{
		Role: RoleAgent, Agent: "backend-lead", Prompt: "after fail", WorkDir: wd1, Turn: 1,
	}); err == nil {
		t.Fatal("expected error for Turn 1 after failed Turn 0, got nil")
	}
}

func TestAgyCLI_EnvelopeValidation(t *testing.T) {
	cases := []struct {
		name   string
		mode   string
		schema string
	}{
		{"missing_usage", "missing_usage", ""},
		{"negative_tokens", "negative_tokens", ""},
		{"inconsistent_total", "inconsistent_total", ""},
		{"missing_conv_id", "missing_conv_id", ""},
		{"missing_structured_output", "missing_structured", `{"type":"object"}`},
		{"null_structured_output", "null_structured", `{"type":"object"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installFakeAgy(t, tc.mode)
			_, err := newAgy(t).Invoke(context.Background(), Request{
				Role:       RoleAgent,
				Agent:      "backend-lead",
				Prompt:     "hi",
				JSONSchema: tc.schema,
			})
			if err == nil {
				t.Fatalf("expected validation error for mode %s, got nil", tc.mode)
			}
		})
	}
}

func TestAgyCLI_StartupProbeFailureReturnsZero(t *testing.T) {
	installFakeAgy(t, "probe_fail")
	if d := newAgy(t).StartupProbe(); d != 0 {
		t.Errorf("StartupProbe() = %v, want 0 on failure", d)
	}
}

func TestAgyCLI_ParentCancelUnwrapsContextCanceled(t *testing.T) {
	installFakeAgy(t, "hang")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := newAgy(t).Invoke(ctx, Request{
		Role:    RoleAgent,
		Agent:   "backend-lead",
		Prompt:  "hi",
		Timeout: 5 * time.Second,
	})
	elapsed := time.Since(start)
	if elapsed >= 2*time.Second {
		t.Errorf("canceled call took %v, want prompt cancel", elapsed)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false; err = %v", err)
	}
	if errors.Is(err, ErrTimeout) {
		t.Errorf("errors.Is(err, ErrTimeout) = true on parent cancel; err = %v", err)
	}
}

func TestAgyCLI_ParentDeadlineEarlierThanRequestTimeout(t *testing.T) {
	installFakeAgy(t, "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := newAgy(t).Invoke(ctx, Request{
		Role:    RoleAgent,
		Agent:   "backend-lead",
		Prompt:  "hi",
		Timeout: 5 * time.Second,
	})
	elapsed := time.Since(start)
	if elapsed >= timeoutReturnBound {
		t.Errorf("timed-out call took %v, want < %v", elapsed, timeoutReturnBound)
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("errors.Is(err, ErrTimeout) = false; err = %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, context.DeadlineExceeded) = false; err = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "5s") {
		t.Errorf("timeout error inaccurately claimed request timeout 5s: %v", err)
	}
}

func TestAgyCLI_TimeoutPreservesCompleteEnvelope(t *testing.T) {
	rec := installFakeAgy(t, "envelope_then_hang")
	sharedStateDir := agyConversationStateDir
	wd := t.TempDir()
	b := newAgy(t)

	resp, err := b.Invoke(context.Background(), Request{
		Role:    RoleAgent,
		Agent:   "backend-lead",
		Prompt:  "hi",
		WorkDir: wd,
		Turn:    0,
		Timeout: 250 * time.Millisecond,
	})
	pid := readChildPID(t, rec)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("errors.Is(err, ErrTimeout) = false; err = %v", err)
	}
	if resp.ConversationID != "conv-before-timeout" {
		t.Errorf("ConversationID = %q, want conv-before-timeout", resp.ConversationID)
	}
	if resp.Usage.InputTokens != 77 || resp.Usage.OutputTokens != 13 ||
		resp.Usage.ThinkingTokens != 4 || resp.Usage.CacheReadTokens != 50 ||
		resp.Usage.Source != UsageReported {
		t.Errorf("Usage = %+v, want {77 13 4 50 reported}", resp.Usage)
	}
	waitGone(t, pid)

	// Because Turn 0 emitted a valid SUCCESS envelope before hanging, both
	// in-memory and cross-process Turn 1 continuity must preserve that ID.
	rec2 := installFakeAgy(t, "multi_turn")
	agyConversationStateDir = sharedStateDir
	if _, err := b.Invoke(context.Background(), Request{
		Role:    RoleAgent,
		Agent:   "backend-lead",
		Prompt:  "follow-up in-process",
		WorkDir: wd,
		Turn:    1,
	}); err != nil {
		t.Fatalf("Turn 1 after timeout-with-envelope error: %v", err)
	}
	argv1, err := os.ReadFile(filepath.Join(rec2, "argv.1"))
	if err != nil {
		t.Fatalf("read argv.1: %v", err)
	}
	if !strings.Contains(string(argv1), "--conversation\nconv-before-timeout\n") {
		t.Errorf("Turn 1 did not resume conv-before-timeout; got:\n%s", argv1)
	}
}

func runServeExecAgy(t *testing.T, req Request) (Response, error) {
	t.Helper()
	in, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := ServeExec(context.Background(), NameAgyCLI, bytes.NewReader(in), &out); err != nil {
		t.Fatalf("ServeExec: %v", err)
	}
	return DecodeExecResult(out.Bytes())
}

func TestServeExec_PreservesAgyStatusError(t *testing.T) {
	installFakeAgy(t, "invalid_model")
	resp, derr := runServeExecAgy(t, Request{
		Role:   RoleAgent,
		Agent:  "backend-lead",
		Prompt: "hi",
		Model:  "does-not-exist",
	})
	if derr == nil {
		t.Fatal("DecodeExecResult returned nil error, want *AgyStatusError")
	}
	var statusErr *AgyStatusError
	if !errors.As(derr, &statusErr) {
		t.Fatalf("expected *AgyStatusError across ServeExec, got %T: %v", derr, derr)
	}
	if statusErr.Status != "ERROR" || statusErr.ExitCode != 1 || !strings.Contains(statusErr.Message, "does-not-exist") {
		t.Errorf("unexpected statusErr: %+v", statusErr)
	}
	if resp.Status != "ERROR" {
		t.Errorf("resp.Status = %q, want ERROR", resp.Status)
	}
}

func TestServeExec_AgyMultiTurnContinuity(t *testing.T) {
	rec := installFakeAgy(t, "multi_turn")
	wd := t.TempDir()

	resp0, err := runServeExecAgy(t, Request{Role: RoleAgent, Agent: "backend-lead", Prompt: "first", WorkDir: wd, Turn: 0})
	if err != nil {
		t.Fatalf("Turn 0 error: %v", err)
	}
	if resp0.ConversationID != "conv-turn-0" {
		t.Fatalf("Turn 0 ConversationID = %q, want conv-turn-0", resp0.ConversationID)
	}

	if _, err := runServeExecAgy(t, Request{Role: RoleAgent, Agent: "backend-lead", Prompt: "second", WorkDir: wd, Turn: 1}); err != nil {
		t.Fatalf("Turn 1 error: %v", err)
	}
	argv2, err := os.ReadFile(filepath.Join(rec, "argv.2"))
	if err != nil {
		t.Fatalf("read argv.2: %v", err)
	}
	if !strings.Contains(string(argv2), "--conversation\nconv-turn-0\n") {
		t.Errorf("Turn 1 missing --conversation conv-turn-0; got:\n%s", argv2)
	}
	if strings.Contains(string(argv2), "--continue\n") {
		t.Errorf("Turn 1 must not use --continue; got:\n%s", argv2)
	}

	entries, err := os.ReadDir(wd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("WorkDir polluted with conversation state files: %v", entries)
	}
}

func TestServeExec_AgyMultiTurnEmptyWorkDir(t *testing.T) {
	rec := installFakeAgy(t, "multi_turn")
	cwd := t.TempDir()
	t.Chdir(cwd)

	resp0, err := runServeExecAgy(t, Request{Role: RoleAgent, Agent: "backend-lead", Prompt: "first", Turn: 0})
	if err != nil {
		t.Fatalf("Turn 0 error: %v", err)
	}
	if resp0.ConversationID != "conv-turn-0" {
		t.Fatalf("Turn 0 ConversationID = %q, want conv-turn-0", resp0.ConversationID)
	}

	if _, err := runServeExecAgy(t, Request{Role: RoleAgent, Agent: "backend-lead", Prompt: "second", Turn: 1}); err != nil {
		t.Fatalf("Turn 1 with empty WorkDir error: %v", err)
	}
	argv2, err := os.ReadFile(filepath.Join(rec, "argv.2"))
	if err != nil {
		t.Fatalf("read argv.2: %v", err)
	}
	if !strings.Contains(string(argv2), "--conversation\nconv-turn-0\n") {
		t.Errorf("Turn 1 missing --conversation conv-turn-0; got:\n%s", argv2)
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("cwd polluted with conversation state files: %v", entries)
	}
}

func TestAgyCLI_WorkDirCanonicalization(t *testing.T) {
	t.Run("relative_absolute_and_symlink_share_continuity", func(t *testing.T) {
		rec := installFakeAgy(t, "multi_turn")
		parent := t.TempDir()
		realWD := filepath.Join(parent, "real-ws")
		if err := os.MkdirAll(realWD, 0o755); err != nil {
			t.Fatal(err)
		}
		linkWD := filepath.Join(parent, "link-ws")
		if err := os.Symlink(realWD, linkWD); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Chdir(parent)

		// Turn 0 via relative spelling.
		if _, err := runServeExecAgy(t, Request{
			Role: RoleAgent, Agent: "backend-lead", Prompt: "t0", WorkDir: "real-ws", Turn: 0,
		}); err != nil {
			t.Fatalf("Turn 0 (relative) error: %v", err)
		}
		// Turn 1 via absolute spelling.
		if _, err := runServeExecAgy(t, Request{
			Role: RoleAgent, Agent: "backend-lead", Prompt: "t1", WorkDir: realWD, Turn: 1,
		}); err != nil {
			t.Fatalf("Turn 1 (absolute) error: %v", err)
		}
		// Turn 2 via symlinked spelling.
		if _, err := runServeExecAgy(t, Request{
			Role: RoleAgent, Agent: "backend-lead", Prompt: "t2", WorkDir: linkWD, Turn: 2,
		}); err != nil {
			t.Fatalf("Turn 2 (symlink) error: %v", err)
		}

		for _, file := range []string{"argv.2", "argv.3"} {
			argv, err := os.ReadFile(filepath.Join(rec, file))
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			if !strings.Contains(string(argv), "--conversation\nconv-turn-0\n") {
				t.Errorf("%s missing --conversation conv-turn-0; got:\n%s", file, argv)
			}
		}
	})

	t.Run("same_relative_workdir_in_different_cwds_do_not_collide", func(t *testing.T) {
		installFakeAgy(t, "multi_turn")
		dirA := t.TempDir()
		dirB := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dirA, "workspace"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dirB, "workspace"), 0o755); err != nil {
			t.Fatal(err)
		}

		t.Chdir(dirA)
		if _, err := runServeExecAgy(t, Request{
			Role: RoleAgent, Agent: "backend-lead", Prompt: "in A", WorkDir: "workspace", Turn: 0,
		}); err != nil {
			t.Fatalf("Turn 0 in dirA error: %v", err)
		}

		t.Chdir(dirB)
		if _, err := runServeExecAgy(t, Request{
			Role: RoleAgent, Agent: "backend-lead", Prompt: "in B", WorkDir: "workspace", Turn: 1,
		}); err == nil {
			t.Fatal("expected Turn 1 in dirB with relative WorkDir 'workspace' to fail, but it inherited dirA's conversation")
		}
	})
}

func TestAgyCLI_RejectedTurnZeroClearsPriorConversation(t *testing.T) {
	cases := []struct {
		name string
		bad  func(wd string) Request
	}{
		{
			name: "oversized_prompt",
			bad: func(wd string) Request {
				return Request{
					Role:    RoleAgent,
					Agent:   "backend-lead",
					Prompt:  strings.Repeat("x", MaxAgyArgvPromptBytes+1),
					WorkDir: wd,
					Turn:    0,
				}
			},
		},
		{
			name: "non_nil_tool_trust",
			bad: func(wd string) Request {
				return Request{
					Role:      RoleAgent,
					Agent:     "backend-lead",
					Prompt:    "reset",
					WorkDir:   wd,
					Turn:      0,
					ToolTrust: NewToolTrust(nil),
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installFakeAgy(t, "multi_turn")
			wd := t.TempDir()
			b := newAgy(t)

			if _, err := b.Invoke(context.Background(), Request{
				Role: RoleAgent, Agent: "backend-lead", Prompt: "first", WorkDir: wd, Turn: 0,
			}); err != nil {
				t.Fatalf("initial Turn 0 error: %v", err)
			}

			if _, err := b.Invoke(context.Background(), tc.bad(wd)); err == nil {
				t.Fatal("expected validation error on rejected Turn 0, got nil")
			}

			// In-process Turn 1 must fail loudly rather than resuming the old conversation.
			if _, err := b.Invoke(context.Background(), Request{
				Role: RoleAgent, Agent: "backend-lead", Prompt: "after rejected turn 0", WorkDir: wd, Turn: 1,
			}); err == nil {
				t.Fatal("expected in-process Turn 1 after rejected Turn 0 to fail, got nil")
			}

			// Cross-process ServeExec Turn 1 must also fail loudly.
			if _, err := runServeExecAgy(t, Request{
				Role: RoleAgent, Agent: "backend-lead", Prompt: "after rejected turn 0 via helper", WorkDir: wd, Turn: 1,
			}); err == nil {
				t.Fatal("expected ServeExec Turn 1 after rejected Turn 0 to fail, got nil")
			}
		})
	}
}

func TestAgyCLI_StateHardening(t *testing.T) {
	t.Run("default_state_dir_uses_per_user_cache", func(t *testing.T) {
		orig := agyConversationStateDir
		agyConversationStateDir = ""
		t.Cleanup(func() { agyConversationStateDir = orig })

		fakeCache := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", fakeCache)

		got, err := resolveAgyConversationStateDir()
		if err != nil {
			t.Fatalf("resolveAgyConversationStateDir() error: %v", err)
		}
		wantPrefix := filepath.Join(fakeCache, "kairon")
		if !strings.HasPrefix(got, wantPrefix+string(filepath.Separator)) {
			t.Errorf("state dir = %q, want under %q (not shared os.TempDir)", got, wantPrefix)
		}
	})

	t.Run("rejects_permissive_state_directory", func(t *testing.T) {
		rec := installFakeAgy(t, "success")
		if err := os.MkdirAll(agyConversationStateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(agyConversationStateDir, 0o777); err != nil {
			t.Fatal(err)
		}
		_, err := newAgy(t).Invoke(context.Background(), Request{
			Role:    RoleAgent,
			Agent:   "backend-lead",
			Prompt:  "hi",
			WorkDir: t.TempDir(),
		})
		if err == nil {
			t.Fatal("expected error for world-writable state directory, got nil")
		}
		assertNoSpawn(t, rec)
	})

	t.Run("rejects_permissive_state_file", func(t *testing.T) {
		rec := installFakeAgy(t, "success")
		wd := t.TempDir()
		canonWD, err := canonicalWorkDir(wd)
		if err != nil {
			t.Fatal(err)
		}
		key := conversationKeyForDir(canonWD, RoleAgent, "backend-lead")
		if err := os.MkdirAll(agyConversationStateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sf := filepath.Join(agyConversationStateDir, agyConversationStateFileName(key))
		if err := os.WriteFile(sf, []byte("planted-id"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(sf, 0o644); err != nil {
			t.Fatal(err)
		}

		for _, turn := range []int{0, 1} {
			if _, err := runServeExecAgy(t, Request{
				Role: RoleAgent, Agent: "backend-lead", Prompt: "hi", WorkDir: wd, Turn: turn,
			}); err == nil {
				t.Fatalf("Turn %d: expected error for permissive state file, got nil", turn)
			}
		}
		assertNoSpawn(t, rec)
	})

	t.Run("rejects_symlinked_state_directory", func(t *testing.T) {
		rec := installFakeAgy(t, "success")
		realDir := t.TempDir()
		if err := os.Chmod(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		linkDir := filepath.Join(t.TempDir(), "state-link")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		agyConversationStateDir = linkDir

		if _, err := newAgy(t).Invoke(context.Background(), Request{
			Role: RoleAgent, Agent: "backend-lead", Prompt: "hi", WorkDir: t.TempDir(),
		}); err == nil {
			t.Fatal("expected error for symlinked state directory, got nil")
		}
		assertNoSpawn(t, rec)
	})

	t.Run("rejects_symlinked_state_file_without_clobbering_target", func(t *testing.T) {
		rec := installFakeAgy(t, "success")
		wd := t.TempDir()
		canonWD, err := canonicalWorkDir(wd)
		if err != nil {
			t.Fatal(err)
		}
		key := conversationKeyForDir(canonWD, RoleAgent, "backend-lead")
		if err := os.MkdirAll(agyConversationStateDir, 0o700); err != nil {
			t.Fatal(err)
		}

		victim := filepath.Join(t.TempDir(), "victim.txt")
		if err := os.WriteFile(victim, []byte("keep-me"), 0o600); err != nil {
			t.Fatal(err)
		}
		sf := filepath.Join(agyConversationStateDir, agyConversationStateFileName(key))
		if err := os.Symlink(victim, sf); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		for _, req := range []Request{
			{Role: RoleAgent, Agent: "backend-lead", Prompt: "t0", WorkDir: wd, Turn: 0},
			{Role: RoleAgent, Agent: "backend-lead", Prompt: "t1", WorkDir: wd, Turn: 1},
			{Role: RoleAgent, Agent: "backend-lead", Prompt: "explicit", WorkDir: wd, Conversation: "conv-explicit"},
		} {
			if _, err := runServeExecAgy(t, req); err == nil {
				t.Fatalf("expected symlinked state file to fail for req (Turn=%d Conversation=%q), got nil", req.Turn, req.Conversation)
			}
		}
		assertNoSpawn(t, rec)

		gotVictim, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotVictim) != "keep-me" {
			t.Fatalf("symlink target was modified: got %q, want %q", string(gotVictim), "keep-me")
		}
	})
}
