package inference

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// installFakeAgy places an executable fake `agy` script on a temp PATH and
// returns a directory where the script records argv and pwd.
func installFakeAgy(t *testing.T, mode string) string {
	t.Helper()
	binDir := t.TempDir()
	recDir := t.TempDir()

	script := `#!/bin/sh
mode="` + mode + `"
rec="` + recDir + `"

if [ "$1" = "--version" ]; then
  echo "agy 1.5.22-fake"
  exit 0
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
  leftover)
    sleep 5 &
    echo $! > "$rec/child.pid"
    cat <<'JSON'
{"conversation_id":"conv-leftover","status":"SUCCESS","response":"ok","duration_seconds":0.1,"num_turns":1,"usage":{"input_tokens":100,"output_tokens":5,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":105}}
JSON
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
		JSONSchema:   `{"type":"object"}`,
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
		"--json-schema", `{"type":"object"}`,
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
	installFakeAgy(t, "schema")
	resp, err := newAgy(t).Invoke(context.Background(), Request{
		Role:       RoleJudge,
		Agent:      "ignored-for-judge",
		Prompt:     "Parse v2.14.3",
		JSONSchema: `{"type":"object"}`,
	})
	if err != nil {
		t.Fatalf("Invoke() unexpected error: %v", err)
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
	_, err := newAgy(t).Invoke(context.Background(), Request{Role: RoleAgent, Prompt: "hi"})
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
	_, err := newAgy(t).Invoke(context.Background(), Request{Role: RoleAgent, Prompt: "hi"})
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
