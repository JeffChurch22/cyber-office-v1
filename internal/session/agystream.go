package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jbrinkman/kairon/internal/inference"
	"github.com/jbrinkman/kairon/internal/kaironbin"
)

const (
	// StreamEventInit is emitted once when an agy stream-json session starts.
	StreamEventInit = "init"
	// StreamEventStepUpdate is emitted as steps transition or stream text deltas.
	StreamEventStepUpdate = "step_update"
	// StreamEventResult is emitted once at the end of each turn.
	StreamEventResult = "result"

	defaultAgyBinary            = "agy"
	defaultGracefulCloseTimeout = 5 * time.Second
	defaultForceKillWait        = 250 * time.Millisecond
	defaultStreamWaitDelay      = time.Second
	defaultSubscriberBuffer     = 64
	maxStreamLineBytes          = 16 << 20 // 16 MiB safety cap per NDJSON line (input and output)
	maxStderrBufferBytes        = 64 << 10 // 64 KiB retained stderr tail
	maxStderrErrorBytes         = 4 << 10  // 4 KiB stderr tail included in error messages
)

var (
	// ErrInvalidStreamInput is returned for malformed JSON, empty input, or invalid content blocks.
	ErrInvalidStreamInput = errors.New("agy stream: invalid input")
	// ErrUnsupportedStreamEvent is returned for unsupported events such as control_request.
	ErrUnsupportedStreamEvent = errors.New("agy stream: unsupported input event")
	// ErrSlashCommandInStream is returned when a prompt starts with a CLI slash command.
	ErrSlashCommandInStream = errors.New("agy stream: slash commands are not supported in stream-json input")
	// ErrStreamClosed is returned when sending to a closed or aborted stream session.
	ErrStreamClosed = errors.New("agy stream: session closed")
	// ErrStreamProtocol is returned when agy emits invalid or inconsistent stream-json output.
	ErrStreamProtocol = errors.New("agy stream: protocol error")
)

// newAgyStreamCommand constructs the subprocess command. Tests swap this to
// invoke an in-binary helper process instead of a real agy binary.
var newAgyStreamCommand = func(ctx context.Context, binary string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, binary, args...)
}

// AgyStreamConfig configures a warm multi-turn `agy` stream-json session.
type AgyStreamConfig struct {
	Binary               string
	ConversationID       string
	Model                string
	Effort               string
	Agent                string
	JSONSchema           string
	WorkDir              string
	Env                  []string
	GracefulCloseTimeout time.Duration
}

// StreamEvent represents one NDJSON line emitted by `agy --output-format stream-json`.
type StreamEvent struct {
	Event          string            `json:"event"`
	ConversationID string            `json:"conversation_id,omitempty"`
	Init           *AgyInitPayload   `json:"init,omitempty"`
	StepUpdate     *AgyStepUpdate    `json:"step_update,omitempty"`
	Result         *AgyResultPayload `json:"result,omitempty"`
	Raw            json.RawMessage   `json:"-"`
}

// AgyInitPayload holds the session configuration sent once in the `init` event.
type AgyInitPayload struct {
	CWD            string          `json:"cwd,omitempty"`
	Tools          []string        `json:"tools,omitempty"`
	PermissionMode string          `json:"permission_mode,omitempty"`
	Model          string          `json:"model,omitempty"`
	Agent          string          `json:"agent,omitempty"`
	JSONSchema     json.RawMessage `json:"json_schema,omitempty"`
}

// AgyStepUpdate holds live progress for a single step inside a turn.
type AgyStepUpdate struct {
	ConversationID  string           `json:"conversation_id,omitempty"`
	StepIndex       int              `json:"step_index"`
	State           string           `json:"state,omitempty"`
	StepType        string           `json:"step_type,omitempty"`
	ToolName        string           `json:"tool_name,omitempty"`
	TextDelta       string           `json:"text_delta,omitempty"`
	DurationSeconds float64          `json:"duration_seconds,omitempty"`
	Usage           *AgyStreamUsage  `json:"usage,omitempty"`
	ToolInfo        *AgyToolInfo     `json:"tool_info,omitempty"`
	SubagentInfo    *AgySubagentInfo `json:"subagent_info,omitempty"`
}

// AgyToolInfo captures a tool call's arguments, output, and optional error.
type AgyToolInfo struct {
	Name       string          `json:"name,omitempty"`
	Parameters json.RawMessage `json:"parameters,omitempty"`
	Output     string          `json:"output,omitempty"`
	Error      *AgyToolError   `json:"error,omitempty"`
}

// AgyToolError describes a tool failure reported inside tool_info.
type AgyToolError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

// AgySubagentInfo lists subagents started during a step.
type AgySubagentInfo struct {
	Subagents []AgySubagentEntry `json:"subagents,omitempty"`
}

// AgySubagentEntry describes one spawned subagent.
type AgySubagentEntry struct {
	TypeName       string   `json:"type_name,omitempty"`
	Role           string   `json:"role,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	LogURI         string   `json:"log_uri,omitempty"`
	WorkspaceURIs  []string `json:"workspace_uris,omitempty"`
}

// AgyStreamUsage holds token counts reported in step_update and result events.
type AgyStreamUsage struct {
	InputTokens     int  `json:"input_tokens"`
	OutputTokens    int  `json:"output_tokens"`
	ThinkingTokens  int  `json:"thinking_tokens"`
	CacheReadTokens int  `json:"cache_read_tokens"`
	TotalTokens     *int `json:"total_tokens,omitempty"`
}

// AgyResultPayload holds the end-of-turn envelope emitted by `agy`.
type AgyResultPayload struct {
	ConversationID   string          `json:"conversation_id"`
	Status           string          `json:"status"`
	Response         string          `json:"response"`
	Error            string          `json:"error,omitempty"`
	DurationSeconds  float64         `json:"duration_seconds"`
	NumTurns         int             `json:"num_turns"`
	StructuredOutput json.RawMessage `json:"structured_output,omitempty"`
	JSONSchema       json.RawMessage `json:"json_schema,omitempty"`
	Usage            *AgyStreamUsage `json:"usage,omitempty"`
}

// TurnResult returns the per-turn reply and both per-turn delta and cumulative
// session counters.
type TurnResult struct {
	ConversationID     string
	Status             string
	Response           string
	StructuredOutput   json.RawMessage
	TurnUsage          inference.Usage
	CumulativeUsage    inference.Usage
	TurnDuration       time.Duration
	CumulativeDuration time.Duration
	NumTurns           int
	TurnIndex          int
	RawResult          *AgyResultPayload
}

type streamSubscriber struct {
	ch     chan StreamEvent
	closed bool
}

// AgyStreamSession manages a single warm `agy --input-format stream-json`
// subprocess across multiple turns.
type AgyStreamSession struct {
	cfg     AgyStreamConfig
	command string

	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     *os.File
	stderr     *os.File
	procCtx    context.Context
	procCancel context.CancelFunc

	turnSem chan struct{} // buffered(1) semaphore serializing SendTurn / SendRawLine

	mu             sync.Mutex
	closed         bool
	readerDone     bool
	readerErr      error
	conversationID string
	initPayload    *AgyInitPayload
	initCount      int
	pendingResult  chan *AgyResultPayload
	waitReturned   bool
	waitErr        error
	turnIndex      int
	hasCumulative  bool
	prevUsage      inference.Usage
	prevDuration   time.Duration
	prevNumTurns   int

	subMu         sync.Mutex
	subsClosed    bool
	initEvent     *StreamEvent
	subs          map[*streamSubscriber]struct{}
	droppedEvents atomic.Uint64

	stderrMu  sync.Mutex
	stderrBuf []byte

	closing      atomic.Bool
	readerDoneCh chan struct{}
	stderrDoneCh chan struct{}
	waitDone     chan struct{}
	closeDone    chan struct{}
	closeOnce    sync.Once
	closeErr     error
}

// AgyStreamArgs builds the argv slice and redacted display string for a warm
// stream-json `agy` session. It never includes `-p`, `--print`, or `--prompt`.
func AgyStreamArgs(cfg AgyStreamConfig) ([]string, string) {
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json"}
	display := []string{"agy", "--input-format", "stream-json", "--output-format", "stream-json"}

	if cfg.ConversationID != "" {
		args = append(args, "--conversation", cfg.ConversationID)
		display = append(display, "--conversation", cfg.ConversationID)
	}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
		display = append(display, "--model", cfg.Model)
	}
	if cfg.Effort != "" {
		args = append(args, "--effort", cfg.Effort)
		display = append(display, "--effort", cfg.Effort)
	}
	if cfg.Agent != "" {
		args = append(args, "--agent", cfg.Agent)
		display = append(display, "--agent", cfg.Agent)
	}
	if cfg.JSONSchema != "" {
		args = append(args, "--json-schema", cfg.JSONSchema)
		display = append(display, "--json-schema", "<schema>")
	}
	return args, strings.Join(display, " ")
}

func validateAgyStreamConfig(cfg AgyStreamConfig) error {
	for name, val := range map[string]string{
		"Binary":         cfg.Binary,
		"ConversationID": cfg.ConversationID,
		"Model":          cfg.Model,
		"Effort":         cfg.Effort,
		"Agent":          cfg.Agent,
		"JSONSchema":     cfg.JSONSchema,
	} {
		if val != "" && strings.TrimSpace(val) == "" {
			return fmt.Errorf("%w: %s cannot be whitespace-only", ErrInvalidStreamInput, name)
		}
	}
	if cfg.GracefulCloseTimeout < 0 {
		return fmt.Errorf("%w: GracefulCloseTimeout cannot be negative", ErrInvalidStreamInput)
	}
	return nil
}

// ValidateUserPrompt rejects empty prompts and CLI slash commands before writing
// to a stream-json session.
func ValidateUserPrompt(prompt string) error {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return fmt.Errorf("%w: prompt is empty", ErrInvalidStreamInput)
	}
	if strings.HasPrefix(trimmed, "/") {
		return fmt.Errorf("%w: %q", ErrSlashCommandInStream, firstToken(trimmed))
	}
	return nil
}

// ValidateStreamInputLine checks that a raw NDJSON input line is a valid `user`
// event with text-only content, no unknown or duplicate JSON keys, and no CLI
// slash commands.
func ValidateStreamInputLine(line []byte) error {
	_, err := normalizeStreamInputLine(line)
	return err
}

func checkNoDuplicateJSONKeys(line []byte) error {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	if err := validateJSONValueNoDuplicates(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("unexpected trailing JSON data")
	}
	return nil
}

func validateJSONValueNoDuplicates(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := kt.(string)
			if !ok {
				return fmt.Errorf("expected object key string")
			}
			if _, dup := seen[key]; dup {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = struct{}{}
			if err := validateJSONValueNoDuplicates(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case '[':
		for dec.More() {
			if err := validateJSONValueNoDuplicates(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	default:
		return fmt.Errorf("unexpected delimiter %q", delim)
	}
}

func rejectUnknownKeys(obj map[string]json.RawMessage, allowed ...string) error {
	for k := range obj {
		ok := false
		for _, a := range allowed {
			if k == a {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("%w: unknown field %q", ErrInvalidStreamInput, k)
		}
	}
	return nil
}

func normalizeStreamInputLine(line []byte) ([]byte, error) {
	if len(line) == 0 {
		return nil, fmt.Errorf("%w: empty line", ErrInvalidStreamInput)
	}
	if len(line) > maxStreamLineBytes {
		return nil, fmt.Errorf("%w: input line exceeds %d bytes", ErrInvalidStreamInput, maxStreamLineBytes)
	}
	if bytes.IndexByte(line, '\n') >= 0 || bytes.IndexByte(line, '\r') >= 0 {
		return nil, fmt.Errorf("%w: input line must not contain newlines", ErrInvalidStreamInput)
	}
	if err := checkNoDuplicateJSONKeys(line); err != nil {
		return nil, fmt.Errorf("%w: malformed JSON: %v", ErrInvalidStreamInput, err)
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(line, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%w: malformed JSON object: %v", ErrInvalidStreamInput, err)
	}
	rawEvent, ok := obj["event"]
	if !ok {
		return nil, fmt.Errorf("%w: missing required \"event\" field", ErrInvalidStreamInput)
	}
	var eventName string
	if err := json.Unmarshal(rawEvent, &eventName); err != nil || strings.TrimSpace(eventName) == "" {
		return nil, fmt.Errorf("%w: \"event\" must be a non-empty string", ErrInvalidStreamInput)
	}
	if eventName != "user" {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedStreamEvent, eventName)
	}
	if err := rejectUnknownKeys(obj, "event", "message"); err != nil {
		return nil, err
	}

	rawMsg, ok := obj["message"]
	if !ok {
		return nil, fmt.Errorf("%w: user event missing \"message\" field", ErrInvalidStreamInput)
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(rawMsg, &msg); err != nil || msg == nil {
		return nil, fmt.Errorf("%w: \"message\" must be an object", ErrInvalidStreamInput)
	}
	if err := rejectUnknownKeys(msg, "content"); err != nil {
		return nil, err
	}
	rawContent, ok := msg["content"]
	if !ok {
		return nil, fmt.Errorf("%w: message missing \"content\" field", ErrInvalidStreamInput)
	}

	trimmedContent := bytes.TrimSpace(rawContent)
	if len(trimmedContent) == 0 {
		return nil, fmt.Errorf("%w: message content is empty", ErrInvalidStreamInput)
	}

	var norm []byte
	var err error
	switch trimmedContent[0] {
	case '"':
		var text string
		if err := json.Unmarshal(trimmedContent, &text); err != nil {
			return nil, fmt.Errorf("%w: invalid content string: %v", ErrInvalidStreamInput, err)
		}
		if err := ValidateUserPrompt(text); err != nil {
			return nil, err
		}
		out := struct {
			Event   string `json:"event"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}{Event: "user"}
		out.Message.Content = text
		norm, err = json.Marshal(out)
	case '[':
		var rawBlocks []map[string]json.RawMessage
		if err := json.Unmarshal(trimmedContent, &rawBlocks); err != nil {
			return nil, fmt.Errorf("%w: invalid content block array: %v", ErrInvalidStreamInput, err)
		}
		if len(rawBlocks) == 0 {
			return nil, fmt.Errorf("%w: content block array is empty", ErrInvalidStreamInput)
		}
		type textBlock struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		blocks := make([]textBlock, 0, len(rawBlocks))
		firstNonEmpty := ""
		for i, rb := range rawBlocks {
			if rb == nil {
				return nil, fmt.Errorf("%w: content block %d must be an object", ErrInvalidStreamInput, i)
			}
			if err := rejectUnknownKeys(rb, "type", "text"); err != nil {
				return nil, fmt.Errorf("%w: content block %d: %v", ErrInvalidStreamInput, i, err)
			}
			var blkType string
			if rawType, ok := rb["type"]; !ok || json.Unmarshal(rawType, &blkType) != nil || blkType != "text" {
				return nil, fmt.Errorf("%w: content block %d has unsupported type %q (only \"text\" is allowed)", ErrInvalidStreamInput, i, blkType)
			}
			var blkText *string
			if rawText, ok := rb["text"]; !ok || json.Unmarshal(rawText, &blkText) != nil || blkText == nil {
				return nil, fmt.Errorf("%w: content block %d missing \"text\" field", ErrInvalidStreamInput, i)
			}
			if firstNonEmpty == "" {
				if t := strings.TrimSpace(*blkText); t != "" {
					firstNonEmpty = t
				}
			}
			blocks = append(blocks, textBlock{Type: "text", Text: *blkText})
		}
		if firstNonEmpty == "" {
			return nil, fmt.Errorf("%w: content blocks contain no text", ErrInvalidStreamInput)
		}
		if strings.HasPrefix(firstNonEmpty, "/") {
			return nil, fmt.Errorf("%w: %q", ErrSlashCommandInStream, firstToken(firstNonEmpty))
		}
		out := struct {
			Event   string `json:"event"`
			Message struct {
				Content []textBlock `json:"content"`
			} `json:"message"`
		}{Event: "user"}
		out.Message.Content = blocks
		norm, err = json.Marshal(out)
	default:
		return nil, fmt.Errorf("%w: content must be a string or array of text blocks", ErrInvalidStreamInput)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: marshaling normalized input: %v", ErrInvalidStreamInput, err)
	}
	if len(norm) > maxStreamLineBytes {
		return nil, fmt.Errorf("%w: normalized input line exceeds %d bytes", ErrInvalidStreamInput, maxStreamLineBytes)
	}
	return norm, nil
}

func firstToken(s string) string {
	if idx := strings.IndexAny(s, " \t"); idx > 0 {
		return s[:idx]
	}
	return s
}

// StartAgyStream spawns a warm `agy` subprocess configured for NDJSON
// stream-json input and output. The ctx argument only guards startup;
// canceling it after StartAgyStream returns does not stop the warm session.
// Pass a fresh context to Close to shut down cleanly.
func StartAgyStream(ctx context.Context, cfg AgyStreamConfig) (*AgyStreamSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateAgyStreamConfig(cfg); err != nil {
		return nil, err
	}
	if cfg.Binary == "" {
		cfg.Binary = defaultAgyBinary
	}
	if cfg.GracefulCloseTimeout == 0 {
		cfg.GracefulCloseTimeout = defaultGracefulCloseTimeout
	}

	args, display := AgyStreamArgs(cfg)
	procCtx, procCancel := context.WithCancel(context.Background())
	cmd := newAgyStreamCommand(procCtx, cfg.Binary, args)
	cmd.WaitDelay = defaultStreamWaitDelay
	if cfg.WorkDir != "" {
		cmd.Dir = cfg.WorkDir
	}
	if cfg.Env != nil {
		cmd.Env = cfg.Env
	} else if cmd.Env == nil {
		cmd.Env = kaironbin.Environ()
	}
	setSysProcAttr(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		procCancel()
		return nil, fmt.Errorf("agy stream: creating stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		procCancel()
		return nil, fmt.Errorf("agy stream: creating stdout pipe: %w", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		procCancel()
		return nil, fmt.Errorf("agy stream: creating stderr pipe: %w", err)
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		procCancel()
		return nil, fmt.Errorf("agy stream: starting %s: %w", cfg.Binary, err)
	}
	// Close parent copies of pipe write ends so readers observe EOF when the child exits.
	_ = stdoutW.Close()
	_ = stderrW.Close()

	s := &AgyStreamSession{
		cfg:            cfg,
		command:        display,
		cmd:            cmd,
		stdin:          stdin,
		stdout:         stdoutR,
		stderr:         stderrR,
		procCtx:        procCtx,
		procCancel:     procCancel,
		turnSem:        make(chan struct{}, 1),
		conversationID: cfg.ConversationID,
		subs:           make(map[*streamSubscriber]struct{}),
		readerDoneCh:   make(chan struct{}),
		stderrDoneCh:   make(chan struct{}),
		waitDone:       make(chan struct{}),
		closeDone:      make(chan struct{}),
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		s.readStdout()
	}()
	go func() {
		defer ioWG.Done()
		s.drainStderr()
	}()
	go s.waitLifecycle(&ioWG)

	return s, nil
}

func waitForDone[T any](ch <-chan T, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

func (s *AgyStreamSession) waitLifecycle(ioWG *sync.WaitGroup) {
	defer close(s.waitDone)

	pid := s.cmd.Process.Pid
	watcherStop := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-s.procCtx.Done():
			s.mu.Lock()
			if !s.waitReturned {
				_ = killProcessGroup(pid)
			}
			s.mu.Unlock()
		case <-watcherStop:
		}
	}()

	// Reap the leader first so an escaped descendant holding stdout/stderr open
	// cannot leave the exited leader as a zombie or stall Close forever.
	err := s.cmd.Wait()
	s.mu.Lock()
	if errors.Is(err, exec.ErrWaitDelay) {
		_ = killProcessGroup(pid)
	}
	s.waitReturned = true
	s.waitErr = err
	s.mu.Unlock()
	close(watcherStop)
	<-watcherDone

	ioDone := make(chan struct{})
	go func() {
		ioWG.Wait()
		close(ioDone)
	}()

	waitBudget := defaultStreamWaitDelay
	if s.closing.Load() {
		waitBudget = defaultForceKillWait
	}
	if !waitForDone(ioDone, waitBudget) {
		_ = s.stdout.Close()
		_ = s.stderr.Close()
		waitForDone(ioDone, defaultForceKillWait)
	}
	_ = s.stdout.Close()
	_ = s.stderr.Close()
}

func appendTail(dst, src []byte, limit int) []byte {
	if limit <= 0 {
		return dst[:0]
	}
	if len(src) >= limit {
		return append(dst[:0], src[len(src)-limit:]...)
	}
	if overflow := len(dst) + len(src) - limit; overflow > 0 {
		copy(dst, dst[overflow:])
		dst = dst[:len(dst)-overflow]
	}
	return append(dst, src...)
}

func (s *AgyStreamSession) drainStderr() {
	defer close(s.stderrDoneCh)
	buf := make([]byte, 4096)
	for {
		n, err := s.stderr.Read(buf)
		if n > 0 {
			s.stderrMu.Lock()
			s.stderrBuf = appendTail(s.stderrBuf, buf[:n], maxStderrBufferBytes)
			s.stderrMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *AgyStreamSession) waitStderr(ctx context.Context) {
	timer := time.NewTimer(defaultForceKillWait)
	defer timer.Stop()
	select {
	case <-s.stderrDoneCh:
	case <-ctx.Done():
	case <-timer.C:
	}
}

func readNDJSONLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var full []byte
	for {
		frag, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(full)+len(frag) > maxBytes {
				return nil, fmt.Errorf("%w: line exceeds %d bytes", ErrStreamProtocol, maxBytes)
			}
			full = append(full, frag...)
			continue
		}
		if len(full)+len(frag) > maxBytes {
			return nil, fmt.Errorf("%w: line exceeds %d bytes", ErrStreamProtocol, maxBytes)
		}
		if len(full) > 0 {
			full = append(full, frag...)
			return full, err
		}
		return frag, err
	}
}

func (s *AgyStreamSession) abortProcess() {
	s.mu.Lock()
	s.closed = true
	if !s.waitReturned && s.cmd != nil && s.cmd.Process != nil {
		_ = killProcessGroup(s.cmd.Process.Pid)
	}
	stdin := s.stdin
	s.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	s.procCancel()
}

func (s *AgyStreamSession) readStdout() {
	var exitErr error
	defer func() {
		s.mu.Lock()
		s.readerDone = true
		s.readerErr = exitErr
		shouldAbort := exitErr != nil || (!s.closed && !s.closing.Load())
		pending := s.pendingResult
		s.pendingResult = nil
		s.mu.Unlock()
		if shouldAbort {
			s.abortProcess()
		}
		if pending != nil {
			close(pending)
		}
		s.closeAllSubscribers()
		close(s.readerDoneCh)
	}()

	reader := bufio.NewReaderSize(s.stdout, 64*1024)
	for {
		line, err := readNDJSONLine(reader, maxStreamLineBytes)
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			ev, parseErr := parseStreamEvent(trimmed)
			if parseErr != nil {
				exitErr = parseErr
				return
			}
			if handleErr := s.handleEvent(ev); handleErr != nil {
				exitErr = handleErr
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
				exitErr = err
			}
			return
		}
	}
}

func parseStreamEvent(line []byte) (StreamEvent, error) {
	var ev StreamEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return StreamEvent{}, fmt.Errorf("%w: malformed stdout JSON: %v", ErrStreamProtocol, err)
	}
	if strings.TrimSpace(ev.Event) == "" {
		return StreamEvent{}, fmt.Errorf("%w: stdout event missing \"event\" field", ErrStreamProtocol)
	}
	ev.Raw = append(json.RawMessage(nil), line...)
	return ev, nil
}

func cloneInitPayload(p *AgyInitPayload) *AgyInitPayload {
	if p == nil {
		return nil
	}
	cp := *p
	if p.Tools != nil {
		cp.Tools = append([]string(nil), p.Tools...)
	}
	if p.JSONSchema != nil {
		cp.JSONSchema = append(json.RawMessage(nil), p.JSONSchema...)
	}
	return &cp
}

func cloneUsage(u *AgyStreamUsage) *AgyStreamUsage {
	if u == nil {
		return nil
	}
	cp := *u
	if u.TotalTokens != nil {
		v := *u.TotalTokens
		cp.TotalTokens = &v
	}
	return &cp
}

func cloneStreamEvent(ev StreamEvent) StreamEvent {
	cp := ev
	if ev.Init != nil {
		cp.Init = cloneInitPayload(ev.Init)
	}
	if ev.StepUpdate != nil {
		su := *ev.StepUpdate
		su.Usage = cloneUsage(ev.StepUpdate.Usage)
		if ev.StepUpdate.ToolInfo != nil {
			ti := *ev.StepUpdate.ToolInfo
			if ti.Parameters != nil {
				ti.Parameters = append(json.RawMessage(nil), ti.Parameters...)
			}
			if ti.Error != nil {
				te := *ti.Error
				ti.Error = &te
			}
			su.ToolInfo = &ti
		}
		if ev.StepUpdate.SubagentInfo != nil {
			si := *ev.StepUpdate.SubagentInfo
			if si.Subagents != nil {
				si.Subagents = make([]AgySubagentEntry, len(ev.StepUpdate.SubagentInfo.Subagents))
				for i, entry := range ev.StepUpdate.SubagentInfo.Subagents {
					ec := entry
					if entry.WorkspaceURIs != nil {
						ec.WorkspaceURIs = append([]string(nil), entry.WorkspaceURIs...)
					}
					si.Subagents[i] = ec
				}
			}
			su.SubagentInfo = &si
		}
		cp.StepUpdate = &su
	}
	if ev.Result != nil {
		r := *ev.Result
		r.Usage = cloneUsage(ev.Result.Usage)
		if r.StructuredOutput != nil {
			r.StructuredOutput = append(json.RawMessage(nil), r.StructuredOutput...)
		}
		if r.JSONSchema != nil {
			r.JSONSchema = append(json.RawMessage(nil), r.JSONSchema...)
		}
		cp.Result = &r
	}
	if ev.Raw != nil {
		cp.Raw = append(json.RawMessage(nil), ev.Raw...)
	}
	return cp
}

func (s *AgyStreamSession) handleEvent(ev StreamEvent) error {
	var pending chan *AgyResultPayload

	if ev.Event == StreamEventInit {
		s.mu.Lock()
		if s.initCount > 0 {
			s.mu.Unlock()
			return fmt.Errorf("%w: duplicate init event", ErrStreamProtocol)
		}
		if ev.ConversationID != "" && s.conversationID != "" && ev.ConversationID != s.conversationID {
			prev := s.conversationID
			s.mu.Unlock()
			return fmt.Errorf("%w: init conversation_id changed from %q to %q", ErrStreamProtocol, prev, ev.ConversationID)
		}
		s.initCount = 1
		if ev.Init != nil {
			s.initPayload = cloneInitPayload(ev.Init)
		}
		if ev.ConversationID != "" {
			s.conversationID = ev.ConversationID
		}
		// Cache and broadcast init under subMu so Subscribe replays it exactly once
		// with no miss or duplicate across the subscribe boundary (lock order: mu -> subMu).
		evCopy := cloneStreamEvent(ev)
		s.subMu.Lock()
		s.initEvent = &evCopy
		s.broadcastLocked(ev)
		s.subMu.Unlock()
		s.mu.Unlock()
		return nil
	}

	s.mu.Lock()
	switch ev.Event {
	case StreamEventStepUpdate:
		if ev.StepUpdate != nil && ev.StepUpdate.ConversationID != "" && s.conversationID == "" {
			s.conversationID = ev.StepUpdate.ConversationID
		}
	case StreamEventResult:
		pending = s.pendingResult
		s.pendingResult = nil
		if pending == nil {
			if s.closing.Load() || s.closed {
				s.mu.Unlock()
				return nil
			}
			s.mu.Unlock()
			return fmt.Errorf("%w: unexpected result event with no pending turn", ErrStreamProtocol)
		}
	}
	s.mu.Unlock()

	// Broadcast to observers first without blocking stdout draining.
	s.broadcast(ev)

	if pending != nil {
		if ev.Result != nil {
			pending <- ev.Result
		} else {
			pending <- &AgyResultPayload{}
		}
	}
	return nil
}

// Subscribe returns a channel that receives stream-json events and an
// unsubscribe function. If the `init` event has already arrived, it is replayed
// once as the first event on the returned channel (even if the stream has since
// closed). Each subscriber receives an isolated copy of event payloads.
// Slow subscribers drop events instead of blocking the subprocess reader.
func (s *AgyStreamSession) Subscribe(bufferSize int) (<-chan StreamEvent, func()) {
	if bufferSize <= 0 {
		bufferSize = defaultSubscriberBuffer
	}
	ch := make(chan StreamEvent, bufferSize)
	sub := &streamSubscriber{ch: ch}

	s.subMu.Lock()
	if s.initEvent != nil {
		ch <- cloneStreamEvent(*s.initEvent)
	}
	if s.subsClosed {
		s.subMu.Unlock()
		close(ch)
		return ch, func() {}
	}
	s.subs[sub] = struct{}{}
	s.subMu.Unlock()

	unsub := func() {
		s.subMu.Lock()
		defer s.subMu.Unlock()
		if !sub.closed {
			sub.closed = true
			delete(s.subs, sub)
			close(sub.ch)
		}
	}
	return ch, unsub
}

func (s *AgyStreamSession) broadcast(ev StreamEvent) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	s.broadcastLocked(ev)
}

func (s *AgyStreamSession) broadcastLocked(ev StreamEvent) {
	if s.subsClosed {
		return
	}
	for sub := range s.subs {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- cloneStreamEvent(ev):
		default:
			s.droppedEvents.Add(1)
		}
	}
}

func (s *AgyStreamSession) closeAllSubscribers() {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	s.subsClosed = true
	for sub := range s.subs {
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
		delete(s.subs, sub)
	}
}

// SendTurn wraps prompt in a `user` event, validates it, writes it to stdin,
// and waits for that turn's `result` event.
func (s *AgyStreamSession) SendTurn(ctx context.Context, prompt string) (TurnResult, error) {
	if err := ValidateUserPrompt(prompt); err != nil {
		return TurnResult{}, err
	}
	if len(prompt) > maxStreamLineBytes {
		return TurnResult{}, fmt.Errorf("%w: prompt exceeds %d bytes", ErrInvalidStreamInput, maxStreamLineBytes)
	}
	payload := struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}{Event: "user"}
	payload.Message.Content = prompt
	line, err := json.Marshal(payload)
	if err != nil {
		return TurnResult{}, err
	}
	if len(line) > maxStreamLineBytes {
		return TurnResult{}, fmt.Errorf("%w: input line exceeds %d bytes", ErrInvalidStreamInput, maxStreamLineBytes)
	}
	return s.sendNormalizedLine(ctx, line)
}

func (s *AgyStreamSession) abortAndClose() {
	s.abortProcess()
	abortCtx, abortCancel := context.WithTimeout(context.Background(), defaultForceKillWait)
	defer abortCancel()
	_ = s.Close(abortCtx)
}

func (s *AgyStreamSession) hasReaderError() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readerErr != nil
}

// SendRawLine validates and normalizes a raw NDJSON input line before writing
// it to stdin with context awareness, then waits for the turn's `result` event.
func (s *AgyStreamSession) SendRawLine(ctx context.Context, rawJSON []byte) (TurnResult, error) {
	norm, err := normalizeStreamInputLine(rawJSON)
	if err != nil {
		return TurnResult{}, err
	}
	return s.sendNormalizedLine(ctx, norm)
}

func turnContextErr(ctx context.Context) error {
	err := ctx.Err()
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("agy stream turn timed out: %w: %w", inference.ErrTimeout, context.DeadlineExceeded)
	}
	return err
}

func (s *AgyStreamSession) sendNormalizedLine(ctx context.Context, norm []byte) (TurnResult, error) {
	if ctx.Err() != nil {
		return TurnResult{}, turnContextErr(ctx)
	}

	select {
	case s.turnSem <- struct{}{}:
		defer func() { <-s.turnSem }()
	case <-ctx.Done():
		return TurnResult{}, turnContextErr(ctx)
	}

	if ctx.Err() != nil {
		return TurnResult{}, turnContextErr(ctx)
	}

	resCh := make(chan *AgyResultPayload, 1)
	s.mu.Lock()
	if s.closed || s.readerDone {
		readerDone := s.readerDone
		rErr := s.readerErr
		s.mu.Unlock()
		if readerDone {
			s.waitStderr(ctx)
		}
		stderr := s.stderrForError()
		switch {
		case rErr != nil && errors.Is(rErr, ErrStreamProtocol) && stderr != "":
			return TurnResult{}, fmt.Errorf("%w: %w (stderr: %s)", ErrStreamClosed, rErr, stderr)
		case rErr != nil && errors.Is(rErr, ErrStreamProtocol):
			return TurnResult{}, fmt.Errorf("%w: %w", ErrStreamClosed, rErr)
		case stderr != "":
			return TurnResult{}, fmt.Errorf("%w: %s", ErrStreamClosed, stderr)
		default:
			return TurnResult{}, ErrStreamClosed
		}
	}
	stdin := s.stdin
	s.pendingResult = resCh
	s.mu.Unlock()

	out := make([]byte, len(norm)+1)
	copy(out, norm)
	out[len(norm)] = '\n'

	writeDone := make(chan error, 1)
	go func() {
		n, wErr := stdin.Write(out)
		if wErr == nil && n != len(out) {
			wErr = io.ErrShortWrite
		}
		writeDone <- wErr
	}()

	select {
	case wErr := <-writeDone:
		if wErr != nil {
			s.clearPending(resCh)
			// Poison on any write error so later turns cannot append onto a partial line.
			s.abortAndClose()
			if s.hasReaderError() {
				return TurnResult{}, s.unexpectedEOFError(ctx)
			}
			return TurnResult{}, fmt.Errorf("%w: writing to stdin: %v", ErrStreamClosed, wErr)
		}
	case <-ctx.Done():
		s.clearPending(resCh)
		// Abort so a blocked or partial write cannot hold turnSem or corrupt the stream.
		s.abortAndClose()
		waitForDone(writeDone, defaultForceKillWait)
		return TurnResult{}, turnContextErr(ctx)
	}

	select {
	case res, ok := <-resCh:
		if !ok {
			return TurnResult{}, s.unexpectedEOFError(ctx)
		}
		tr, err := s.processResult(res)
		if errors.Is(err, ErrStreamProtocol) {
			s.abortAndClose()
		}
		return tr, err
	case <-ctx.Done():
		s.clearPending(resCh)
		// Abort the session so a late result from this turn cannot desync later turns.
		s.abortAndClose()
		return TurnResult{}, turnContextErr(ctx)
	}
}

func (s *AgyStreamSession) clearPending(target chan *AgyResultPayload) {
	s.mu.Lock()
	if s.pendingResult == target {
		s.pendingResult = nil
	}
	s.mu.Unlock()
}

func (s *AgyStreamSession) unexpectedEOFError(ctx context.Context) error {
	s.waitStderr(ctx)
	s.mu.Lock()
	rErr := s.readerErr
	s.mu.Unlock()
	stderr := s.stderrForError()
	switch {
	case rErr != nil && errors.Is(rErr, ErrStreamProtocol) && stderr != "":
		return fmt.Errorf("%w (stderr: %s)", rErr, stderr)
	case rErr != nil && errors.Is(rErr, ErrStreamProtocol):
		return rErr
	case rErr != nil && stderr != "":
		return fmt.Errorf("%w: %v (stderr: %s)", ErrStreamClosed, rErr, stderr)
	case rErr != nil:
		return fmt.Errorf("%w: %v", ErrStreamClosed, rErr)
	case stderr != "":
		return fmt.Errorf("%w: stream ended before result (stderr: %s)", ErrStreamClosed, stderr)
	default:
		return fmt.Errorf("%w: stream ended before result", ErrStreamClosed)
	}
}

func parseStreamUsage(u *AgyStreamUsage) (inference.Usage, error) {
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.ThinkingTokens < 0 || u.CacheReadTokens < 0 {
		return inference.Usage{}, fmt.Errorf("%w: negative token count in usage: %+v", ErrStreamProtocol, *u)
	}
	if u.TotalTokens != nil {
		want := u.InputTokens + u.OutputTokens
		if *u.TotalTokens < 0 || *u.TotalTokens != want {
			return inference.Usage{}, fmt.Errorf("%w: inconsistent total_tokens %d (want %d)", ErrStreamProtocol, *u.TotalTokens, want)
		}
	}
	return inference.Usage{
		InputTokens:     u.InputTokens,
		OutputTokens:    u.OutputTokens,
		ThinkingTokens:  u.ThinkingTokens,
		CacheReadTokens: u.CacheReadTokens,
		Source:          inference.UsageReported,
	}, nil
}

func parseStreamDuration(sec float64) (time.Duration, error) {
	maxSec := float64(math.MaxInt64 / int64(time.Second))
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || sec >= maxSec {
		return 0, fmt.Errorf("%w: invalid duration_seconds %v", ErrStreamProtocol, sec)
	}
	return time.Duration(math.Round(sec * float64(time.Second))), nil
}

func usageDecreased(prev, next inference.Usage) bool {
	return next.InputTokens < prev.InputTokens ||
		next.OutputTokens < prev.OutputTokens ||
		next.ThinkingTokens < prev.ThinkingTokens ||
		next.CacheReadTokens < prev.CacheReadTokens
}

func (s *AgyStreamSession) processResult(res *AgyResultPayload) (TurnResult, error) {
	if res == nil || strings.TrimSpace(res.Status) == "" {
		return TurnResult{}, fmt.Errorf("%w: result missing status field", ErrStreamProtocol)
	}

	cumDur, err := parseStreamDuration(res.DurationSeconds)
	if err != nil {
		return TurnResult{}, err
	}
	if res.NumTurns < 0 {
		return TurnResult{}, fmt.Errorf("%w: negative num_turns %d", ErrStreamProtocol, res.NumTurns)
	}

	var (
		hasUsage bool
		cumUsage inference.Usage
	)
	if res.Usage != nil {
		cumUsage, err = parseStreamUsage(res.Usage)
		if err != nil {
			return TurnResult{}, err
		}
		hasUsage = true
	}

	if res.Status != "SUCCESS" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if res.ConversationID != "" {
			if s.conversationID != "" && res.ConversationID != s.conversationID {
				return TurnResult{}, fmt.Errorf("%w: conversation_id changed from %q to %q", ErrStreamProtocol, s.conversationID, res.ConversationID)
			}
			s.conversationID = res.ConversationID
		}
		var turnUsage inference.Usage
		if hasUsage {
			if s.hasCumulative && usageDecreased(s.prevUsage, cumUsage) {
				return TurnResult{}, fmt.Errorf("%w: cumulative usage decreased from %+v to %+v", ErrStreamProtocol, s.prevUsage, cumUsage)
			}
			turnUsage = inference.Usage{
				InputTokens:     cumUsage.InputTokens - s.prevUsage.InputTokens,
				OutputTokens:    cumUsage.OutputTokens - s.prevUsage.OutputTokens,
				ThinkingTokens:  cumUsage.ThinkingTokens - s.prevUsage.ThinkingTokens,
				CacheReadTokens: cumUsage.CacheReadTokens - s.prevUsage.CacheReadTokens,
				Source:          inference.UsageReported,
			}
			s.prevUsage = cumUsage
			s.hasCumulative = true
		}
		var turnDur time.Duration
		if cumDur >= s.prevDuration {
			turnDur = cumDur - s.prevDuration
			s.prevDuration = cumDur
		}
		if res.NumTurns >= s.prevNumTurns {
			s.prevNumTurns = res.NumTurns
		}
		s.turnIndex++
		convID := res.ConversationID
		if convID == "" {
			convID = s.conversationID
		}
		return TurnResult{
				ConversationID:     convID,
				Status:             res.Status,
				Response:           res.Response,
				TurnUsage:          turnUsage,
				CumulativeUsage:    s.prevUsage,
				TurnDuration:       turnDur,
				CumulativeDuration: s.prevDuration,
				NumTurns:           res.NumTurns,
				TurnIndex:          s.turnIndex,
				RawResult:          res,
			}, &inference.AgyStatusError{
				Status:  res.Status,
				Message: res.Error,
			}
	}

	if strings.TrimSpace(res.ConversationID) == "" {
		return TurnResult{}, fmt.Errorf("%w: SUCCESS result missing conversation_id", ErrStreamProtocol)
	}
	if !hasUsage {
		return TurnResult{}, fmt.Errorf("%w: SUCCESS result missing usage", ErrStreamProtocol)
	}
	if s.cfg.JSONSchema != "" {
		trimmed := bytes.TrimSpace(res.StructuredOutput)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return TurnResult{}, fmt.Errorf("%w: SUCCESS result missing structured_output for JSONSchema", ErrStreamProtocol)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conversationID != "" && res.ConversationID != s.conversationID {
		return TurnResult{}, fmt.Errorf("%w: conversation_id changed from %q to %q", ErrStreamProtocol, s.conversationID, res.ConversationID)
	}
	if s.hasCumulative && usageDecreased(s.prevUsage, cumUsage) {
		return TurnResult{}, fmt.Errorf("%w: cumulative usage decreased from %+v to %+v", ErrStreamProtocol, s.prevUsage, cumUsage)
	}
	if cumDur < s.prevDuration {
		return TurnResult{}, fmt.Errorf("%w: cumulative duration decreased from %v to %v", ErrStreamProtocol, s.prevDuration, cumDur)
	}
	if res.NumTurns < s.prevNumTurns {
		return TurnResult{}, fmt.Errorf("%w: cumulative num_turns decreased from %d to %d", ErrStreamProtocol, s.prevNumTurns, res.NumTurns)
	}

	turnUsage := inference.Usage{
		InputTokens:     cumUsage.InputTokens - s.prevUsage.InputTokens,
		OutputTokens:    cumUsage.OutputTokens - s.prevUsage.OutputTokens,
		ThinkingTokens:  cumUsage.ThinkingTokens - s.prevUsage.ThinkingTokens,
		CacheReadTokens: cumUsage.CacheReadTokens - s.prevUsage.CacheReadTokens,
		Source:          inference.UsageReported,
	}
	turnDur := cumDur - s.prevDuration

	s.conversationID = res.ConversationID
	s.hasCumulative = true
	s.prevUsage = cumUsage
	s.prevDuration = cumDur
	s.prevNumTurns = res.NumTurns
	s.turnIndex++

	return TurnResult{
		ConversationID:     res.ConversationID,
		Status:             res.Status,
		Response:           res.Response,
		StructuredOutput:   res.StructuredOutput,
		TurnUsage:          turnUsage,
		CumulativeUsage:    cumUsage,
		TurnDuration:       turnDur,
		CumulativeDuration: cumDur,
		NumTurns:           res.NumTurns,
		TurnIndex:          s.turnIndex,
		RawResult:          res,
	}, nil
}

// Close closes stdin to request a clean EOF exit, waiting up to ctx's deadline
// (or GracefulCloseTimeout when ctx has none) before terminating the process group.
// An already-expired ctx skips the graceful EOF wait and terminates immediately.
// Shutdown is initiated once, and each caller waits on shared completion or its
// own ctx. The final wait for process teardown is bounded so escaped
// pipe-holding descendants cannot hang shutdown indefinitely.
func (s *AgyStreamSession) Close(ctx context.Context) error {
	graceDeadline := time.Now().Add(s.cfg.GracefulCloseTimeout)
	if dl, hasDeadline := ctx.Deadline(); hasDeadline {
		graceDeadline = dl
	} else if ctx.Err() != nil {
		graceDeadline = time.Now()
	}

	s.closeOnce.Do(func() {
		s.closing.Store(true)
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		go s.runClose(graceDeadline)
	})

	select {
	case <-s.closeDone:
		s.mu.Lock()
		err := s.closeErr
		s.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *AgyStreamSession) runClose(graceDeadline time.Time) {
	defer close(s.closeDone)

	s.mu.Lock()
	stdin := s.stdin
	s.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}

	graceWait := time.Until(graceDeadline)
	if graceWait > 0 {
		waitForDone(s.waitDone, graceWait)
	}
	select {
	case <-s.waitDone:
		s.procCancel()
		s.mu.Lock()
		s.closeErr = s.waitErr
		s.mu.Unlock()
		return
	default:
	}

	// Graceful EOF expired: terminate process group and escalate to SIGKILL.
	s.mu.Lock()
	returned := s.waitReturned
	pid := 0
	if s.cmd.Process != nil {
		pid = s.cmd.Process.Pid
	}
	s.mu.Unlock()

	if !returned && pid > 0 {
		_ = terminateProcess(pid)
		if !waitForDone(s.waitDone, defaultForceKillWait) {
			s.procCancel()
			s.mu.Lock()
			if !s.waitReturned {
				_ = killProcessGroup(pid)
			}
			s.mu.Unlock()
			waitForDone(s.waitDone, defaultStreamWaitDelay)
		}
	} else {
		s.procCancel()
		waitForDone(s.waitDone, defaultStreamWaitDelay)
	}

	s.procCancel()
	s.mu.Lock()
	s.closeErr = s.waitErr
	s.mu.Unlock()
}

// DroppedEvents reports how many observer events were dropped due to slow consumers.
func (s *AgyStreamSession) DroppedEvents() uint64 {
	return s.droppedEvents.Load()
}

// ConversationID returns the current conversation ID, if known.
func (s *AgyStreamSession) ConversationID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conversationID
}

// InitPayload returns a copy of the init payload, or nil before init arrives.
func (s *AgyStreamSession) InitPayload() *AgyInitPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneInitPayload(s.initPayload)
}

// InitCount returns how many init events were received during this process.
func (s *AgyStreamSession) InitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initCount
}

// Stderr returns the retained stderr tail captured from the subprocess.
func (s *AgyStreamSession) Stderr() string {
	s.stderrMu.Lock()
	defer s.stderrMu.Unlock()
	return strings.TrimSpace(string(s.stderrBuf))
}

func (s *AgyStreamSession) stderrForError() string {
	out := s.Stderr()
	if len(out) <= maxStderrErrorBytes {
		return out
	}
	return out[len(out)-maxStderrErrorBytes:]
}

// Command returns the redacted display command line used to start the session.
func (s *AgyStreamSession) Command() string {
	return s.command
}
