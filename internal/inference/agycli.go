package inference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// agyCLIWaitDelay bounds how long Wait lingers for output pipes after the
// call's context is done or the process exits. It mirrors kiroCLIWaitDelay
// as the backstop for a descendant that escapes the process group.
const agyCLIWaitDelay = time.Second

// AgyStatusError is returned when `agy --output-format json` reports a
// terminal status other than SUCCESS (for example ERROR on an unknown --model).
type AgyStatusError struct {
	Status   string
	Message  string
	ExitCode int
}

func (e *AgyStatusError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("agy status %s: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("agy status %s (exit %d)", e.Status, e.ExitCode)
}

// agyJSONEnvelope matches the JSON envelope emitted by `agy -p ... --output-format json`.
type agyJSONEnvelope struct {
	ConversationID   string          `json:"conversation_id"`
	Status           string          `json:"status"`
	Response         string          `json:"response"`
	Error            string          `json:"error"`
	DurationSeconds  float64         `json:"duration_seconds"`
	NumTurns         int             `json:"num_turns"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Usage            agyJSONUsage    `json:"usage"`
}

type agyJSONUsage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	ThinkingTokens  int `json:"thinking_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
	TotalTokens     int `json:"total_tokens"`
}

// agyCLIBackend shells out to the unmodified Antigravity CLI (`agy`).
type agyCLIBackend struct{}

func newAgyCLI() *agyCLIBackend { return &agyCLIBackend{} }

func (*agyCLIBackend) Name() string { return NameAgyCLI }

// Available reports whether `agy` is on PATH.
func (*agyCLIBackend) Available() error {
	_, err := exec.LookPath("agy")
	return err
}

// StartupProbe times `agy --version`.
func (*agyCLIBackend) StartupProbe() time.Duration {
	start := time.Now()
	cmd := exec.Command("agy", "--version")
	_ = cmd.Run()
	return time.Since(start)
}

// newAgyCLICommand builds the `agy` command in its own process group with
// WaitDelay so timeouts kill descendants without hanging Wait.
func newAgyCLICommand(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "agy", args...)
	cmd.WaitDelay = agyCLIWaitDelay
	setProcessGroup(cmd)
	return cmd
}

// AgyCLIArgs builds the argv slice and a human-readable command string for an
// `agy -p ... --output-format json` invocation.
func AgyCLIArgs(req Request) ([]string, string) {
	args := []string{"-p", req.Prompt, "--output-format", "json"}
	display := []string{"agy", "-p", "<prompt>", "--output-format", "json"}

	if req.Model != "" {
		args = append(args, "--model", req.Model)
		display = append(display, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
		display = append(display, "--effort", req.Effort)
	}
	if req.Role == RoleAgent && req.Agent != "" {
		args = append(args, "--agent", req.Agent)
		display = append(display, "--agent", req.Agent)
	}
	if req.JSONSchema != "" {
		args = append(args, "--json-schema", req.JSONSchema)
		display = append(display, "--json-schema", "<schema>")
	}
	if req.Conversation != "" {
		args = append(args, "--conversation", req.Conversation)
		display = append(display, "--conversation", req.Conversation)
	}
	return args, strings.Join(display, " ")
}

func (b *agyCLIBackend) Invoke(ctx context.Context, req Request) (Response, error) {
	switch req.Role {
	case RoleAgent, RoleJudge:
		return b.invokeHeadless(ctx, req)
	default:
		return Response{}, fmt.Errorf("agy backend: unsupported role %q", req.Role)
	}
}

func (*agyCLIBackend) invokeHeadless(parent context.Context, req Request) (Response, error) {
	timeout := timeoutOrDefault(req.Timeout)
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	args, command := AgyCLIArgs(req)
	cmd := newAgyCLICommand(ctx, args)
	if req.WorkDir != "" {
		cmd.Dir = req.WorkDir
	}

	resp := Response{Command: command, Model: req.Model}
	output := &strings.Builder{}
	errOutput := &strings.Builder{}
	cmd.Stdout = output
	cmd.Stderr = errOutput

	start := time.Now()
	runErr := cmd.Run()
	resp.Duration = time.Since(start)
	resp.Stderr = errOutput.String()

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		resp.ExitCode = exitErr.ExitCode()
	}

	// Normal exit with a lingering descendant holding stdout/stderr open is
	// not a failure (mirrors kirocli.go).
	if errors.Is(runErr, exec.ErrWaitDelay) && ctx.Err() == nil {
		runErr = nil
	}

	if ctx.Err() == context.DeadlineExceeded {
		return resp, &invokeError{
			msg:  fmt.Sprintf("agy timeout after %v", timeout),
			errs: []error{ErrTimeout, runErr},
		}
	}

	rawOut := strings.TrimSpace(output.String())
	if rawOut != "" {
		var env agyJSONEnvelope
		if parseErr := json.Unmarshal([]byte(rawOut), &env); parseErr == nil && env.Status != "" {
			resp.ConversationID = env.ConversationID
			resp.Status = env.Status
			resp.Text = env.Response
			resp.StructuredOutput = env.StructuredOutput
			resp.Usage = Usage{
				InputTokens:     env.Usage.InputTokens,
				OutputTokens:    env.Usage.OutputTokens,
				ThinkingTokens:  env.Usage.ThinkingTokens,
				CacheReadTokens: env.Usage.CacheReadTokens,
				Source:          UsageReported,
			}
			if env.Status != "SUCCESS" {
				return resp, &AgyStatusError{
					Status:   env.Status,
					Message:  env.Error,
					ExitCode: resp.ExitCode,
				}
			}
			if runErr != nil {
				return resp, fmt.Errorf("agy invocation failed: %w", runErr)
			}
			return resp, nil
		} else if runErr == nil {
			if parseErr != nil {
				return resp, fmt.Errorf("agy output parse failed: %w", parseErr)
			}
			return resp, fmt.Errorf("agy output missing required status field")
		}
	}

	if runErr != nil {
		return resp, fmt.Errorf("agy invocation failed: %w", runErr)
	}
	return resp, fmt.Errorf("agy produced empty output")
}
