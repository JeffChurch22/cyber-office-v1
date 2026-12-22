package inference

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// agyCLIWaitDelay bounds how long Wait lingers for output pipes after the
// call's context is done or the process exits. It mirrors kiroCLIWaitDelay
// as the backstop for a descendant that escapes the process group.
const agyCLIWaitDelay = time.Second

// MaxAgyArgvPromptBytes caps prompt size passed on argv to `agy -p`. Linux
// MAX_ARG_STRLEN is 128 KiB per argument; failing below that avoids opaque
// E2BIG errors until stdin stream-json delivery lands in CO-003 (#3).
const MaxAgyArgvPromptBytes = 100 * 1024

// ErrPromptTooLarge is returned when a prompt exceeds MaxAgyArgvPromptBytes.
var ErrPromptTooLarge = errors.New("agy prompt exceeds argv size limit")

// agyProbeTimeout bounds StartupProbe so a hung `agy --version` cannot block
// startup indefinitely. It is a package variable so tests can shorten it.
var agyProbeTimeout = 5 * time.Second

// agyConversationStateDir holds per-key conversation IDs for cross-process
// ServeExec calls without polluting Request.WorkDir. Empty defaults to
// filepath.Join(os.TempDir(), "kairon-agy-conversations").
var agyConversationStateDir string

// AgyStatusError is returned when `agy --output-format json` reports a
// terminal status other than SUCCESS (for example ERROR on an unknown --model).
type AgyStatusError struct {
	Status   string `json:"status"`
	Message  string `json:"message,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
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
	Usage            *agyJSONUsage   `json:"usage"`
}

type agyJSONUsage struct {
	InputTokens     int  `json:"input_tokens"`
	OutputTokens    int  `json:"output_tokens"`
	ThinkingTokens  int  `json:"thinking_tokens"`
	CacheReadTokens int  `json:"cache_read_tokens"`
	TotalTokens     *int `json:"total_tokens"`
}

// agyCLIBackend shells out to the unmodified Antigravity CLI (`agy`).
type agyCLIBackend struct {
	mu            sync.Mutex
	conversations map[string]string
}

func newAgyCLI() *agyCLIBackend {
	return &agyCLIBackend{
		conversations: make(map[string]string),
	}
}

func (*agyCLIBackend) Name() string { return NameAgyCLI }

// Available reports whether `agy` is on PATH.
func (*agyCLIBackend) Available() error {
	_, err := exec.LookPath("agy")
	return err
}

// StartupProbe times `agy --version`, bounded by agyProbeTimeout with process
// group cleanup. Backend.StartupProbe returns time.Duration with no error
// channel, so failure or timeout is reported as 0.
func (*agyCLIBackend) StartupProbe() time.Duration {
	ctx, cancel := context.WithTimeout(context.Background(), agyProbeTimeout)
	defer cancel()
	start := time.Now()
	cmd := newAgyCLICommand(ctx, []string{"--version"})
	err := runCommandWithGroupCleanup(ctx, cmd)
	if err != nil || ctx.Err() != nil {
		return 0
	}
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

// runCommandWithGroupCleanup starts cmd in its process group, kills the entire
// group if ctx finishes (even if the leader already exited while a descendant
// holds stdout/stderr open), waits for exit, and kills any surviving members of
// the group before returning so no descendant outlives the turn.
func runCommandWithGroupCleanup(ctx context.Context, cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	waitDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			killProcessGroupID(pid)
		case <-waitDone:
		}
	}()
	runErr := cmd.Wait()
	close(waitDone)
	<-watcherDone
	killProcessGroupID(pid)
	return runErr
}

// AgyCLIArgs builds the argv slice and a human-readable command string for an
// `agy -p ... --output-format json` invocation.
//
// Spec deviation: `agy -p <prompt> --output-format json` requires delivering
// the prompt on argv, exposing it to local process-table observers (e.g. `ps`
// or /proc/<pid>/cmdline) and subjecting it to OS argv size limits. Stdin
// delivery requires `--input-format stream-json --output-format stream-json`,
// tracked in CO-003 (#3). invokeHeadless enforces MaxAgyArgvPromptBytes before
// spawning `agy`.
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

func conversationKey(req Request) string {
	wd := req.WorkDir
	if wd != "" {
		wd = filepath.Clean(wd)
	}
	return wd + "\x00" + string(req.Role) + "\x00" + req.Agent
}

// agyConversationStatePath returns a deterministic state file path for
// cross-process ServeExec continuity when req.WorkDir is set, keeping
// empty-WorkDir invocations strictly in-memory to avoid collisions.
func agyConversationStatePath(req Request, key string) string {
	if strings.TrimSpace(req.WorkDir) == "" {
		return ""
	}
	dir := agyConversationStateDir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "kairon-agy-conversations")
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, fmt.Sprintf("%x.id", sum))
}

func (b *agyCLIBackend) Invoke(ctx context.Context, req Request) (Response, error) {
	switch req.Role {
	case RoleAgent, RoleJudge:
		return b.invokeHeadless(ctx, req)
	default:
		return Response{}, fmt.Errorf("agy backend: unsupported role %q", req.Role)
	}
}

func validateAgyRequest(req Request) error {
	if req.Turn < 0 {
		return fmt.Errorf("agy backend: invalid negative turn %d", req.Turn)
	}
	if len(req.Prompt) > MaxAgyArgvPromptBytes {
		return fmt.Errorf("%w: %d bytes (max %d); stdin stream-json delivery is tracked in CO-003 (#3)", ErrPromptTooLarge, len(req.Prompt), MaxAgyArgvPromptBytes)
	}
	if req.Role == RoleAgent {
		if strings.TrimSpace(req.Agent) == "" {
			return errors.New("agy backend: RoleAgent request requires non-empty Agent")
		}
		if req.ToolTrust != nil {
			return errors.New("agy backend: ToolTrust restrictions are not enforceable in headless mode yet (tracked in CO-005 #5 / CO-012 #12)")
		}
		if strings.TrimSpace(req.AgentConfigDir) != "" {
			return errors.New("agy backend: AgentConfigDir overlay is not supported yet (tracked in CO-012 #12)")
		}
	}
	return nil
}

func parseAgyEnvelope(rawOut string) (agyJSONEnvelope, error) {
	var env agyJSONEnvelope
	if err := json.Unmarshal([]byte(rawOut), &env); err != nil {
		return agyJSONEnvelope{}, err
	}
	return env, nil
}

func usageCountsNonNegative(u *agyJSONUsage) bool {
	if u == nil {
		return false
	}
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.ThinkingTokens < 0 || u.CacheReadTokens < 0 {
		return false
	}
	if u.TotalTokens != nil && *u.TotalTokens < 0 {
		return false
	}
	return true
}

func applyAgyEnvelope(resp *Response, env agyJSONEnvelope) {
	resp.ConversationID = env.ConversationID
	resp.Status = env.Status
	resp.Text = env.Response
	resp.StructuredOutput = env.StructuredOutput
	if usageCountsNonNegative(env.Usage) {
		resp.Usage = Usage{
			InputTokens:     env.Usage.InputTokens,
			OutputTokens:    env.Usage.OutputTokens,
			ThinkingTokens:  env.Usage.ThinkingTokens,
			CacheReadTokens: env.Usage.CacheReadTokens,
			Source:          UsageReported,
		}
	}
}

func validateAgySuccessEnvelope(req Request, env agyJSONEnvelope) error {
	if strings.TrimSpace(env.ConversationID) == "" {
		return errors.New("agy output missing conversation_id on SUCCESS")
	}
	if env.Usage == nil {
		return errors.New("agy output missing usage on SUCCESS")
	}
	if !usageCountsNonNegative(env.Usage) {
		return fmt.Errorf("agy output contains negative token count: %+v", *env.Usage)
	}
	if env.Usage.TotalTokens != nil {
		want := env.Usage.InputTokens + env.Usage.OutputTokens
		if *env.Usage.TotalTokens != want {
			return fmt.Errorf("agy output inconsistent total_tokens %d (want input %d + output %d = %d)",
				*env.Usage.TotalTokens, env.Usage.InputTokens, env.Usage.OutputTokens, want)
		}
	}
	if req.JSONSchema != "" {
		trimmed := bytes.TrimSpace(env.StructuredOutput)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return errors.New("agy output missing structured_output for JSONSchema request")
		}
	}
	return nil
}

func (b *agyCLIBackend) invokeHeadless(parent context.Context, req Request) (Response, error) {
	if err := validateAgyRequest(req); err != nil {
		return Response{}, err
	}

	key := conversationKey(req)
	statePath := agyConversationStatePath(req, key)
	if req.Conversation == "" {
		b.mu.Lock()
		if req.Turn > 0 {
			storedID := b.conversations[key]
			b.mu.Unlock()
			if storedID == "" && statePath != "" {
				if data, err := os.ReadFile(statePath); err == nil {
					storedID = strings.TrimSpace(string(data))
				}
			}
			if storedID == "" {
				return Response{}, fmt.Errorf("agy backend: cannot continue turn %d without a prior conversation ID", req.Turn)
			}
			req.Conversation = storedID
		} else {
			delete(b.conversations, key)
			b.mu.Unlock()
			if statePath != "" {
				if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
					return Response{}, fmt.Errorf("agy backend: clearing stale conversation state: %w", err)
				}
			}
		}
	}

	reqTimeout := timeoutOrDefault(req.Timeout)
	effectiveTimeout := reqTimeout
	parentLimited := false
	if d, ok := parent.Deadline(); ok {
		rem := time.Until(d)
		if rem < effectiveTimeout {
			if rem < 0 {
				rem = 0
			}
			effectiveTimeout = rem
			parentLimited = true
		}
	}
	ctx, cancel := context.WithTimeout(parent, reqTimeout)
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
	runErr := runCommandWithGroupCleanup(ctx, cmd)
	resp.Duration = time.Since(start)
	resp.Stderr = errOutput.String()

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		resp.ExitCode = exitErr.ExitCode()
	}

	rawOut := strings.TrimSpace(output.String())
	var env agyJSONEnvelope
	var parseErr error
	hasEnvelope := false
	if rawOut != "" {
		env, parseErr = parseAgyEnvelope(rawOut)
		if parseErr == nil && env.Status != "" {
			hasEnvelope = true
			applyAgyEnvelope(&resp, env)
		}
	}

	// Check context termination first so parent cancellation unwraps to
	// context.Canceled (not ErrTimeout), and timeouts preserve any complete
	// envelope already written to stdout before a lingering child held it open.
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.Canceled) {
			return resp, &invokeError{
				msg:  "agy invocation canceled",
				errs: []error{context.Canceled, runErr},
			}
		}
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			msg := fmt.Sprintf("agy timeout after %v", reqTimeout)
			if parentLimited {
				msg = fmt.Sprintf("agy timeout after %v (parent deadline)", effectiveTimeout.Round(time.Millisecond))
			}
			return resp, &invokeError{
				msg:  msg,
				errs: []error{ErrTimeout, context.DeadlineExceeded, runErr},
			}
		}
	}

	// Normal exit with a lingering descendant holding stdout/stderr open is
	// not a failure (mirrors kirocli.go); runCommandWithGroupCleanup already
	// killed the process group before returning here.
	if errors.Is(runErr, exec.ErrWaitDelay) && ctx.Err() == nil {
		runErr = nil
	}

	if hasEnvelope {
		if env.Status != "SUCCESS" {
			return resp, &AgyStatusError{
				Status:   env.Status,
				Message:  env.Error,
				ExitCode: resp.ExitCode,
			}
		}
		if err := validateAgySuccessEnvelope(req, env); err != nil {
			return resp, err
		}
		if runErr != nil {
			return resp, fmt.Errorf("agy invocation failed: %w", runErr)
		}
		b.mu.Lock()
		if b.conversations == nil {
			b.conversations = make(map[string]string)
		}
		b.conversations[key] = env.ConversationID
		b.mu.Unlock()
		if statePath != "" {
			if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
				return resp, fmt.Errorf("agy backend: creating conversation state dir: %w", err)
			}
			if err := os.WriteFile(statePath, []byte(env.ConversationID), 0o600); err != nil {
				return resp, fmt.Errorf("agy backend: writing conversation state: %w", err)
			}
		}
		return resp, nil
	}

	if rawOut != "" && runErr == nil {
		if parseErr != nil {
			return resp, fmt.Errorf("agy output parse failed: %w", parseErr)
		}
		return resp, errors.New("agy output missing required status field")
	}

	if runErr != nil {
		return resp, fmt.Errorf("agy invocation failed: %w", runErr)
	}
	return resp, errors.New("agy produced empty output")
}
