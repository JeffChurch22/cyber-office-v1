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
	defaultSubscriberBuffer     = 64
	maxStreamLineBytes          = 16 << 20 // 16 MiB safety cap per NDJSON line
	maxStderrBufferBytes        = 64 << 10 // 64 KiB retained stderr tail/head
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
	stdout     io.ReadCloser
	stderr     io.ReadCloser
	procCtx    context.Context
	procCancel context.CancelFunc

	turnMu sync.Mutex // serializes SendTurn / SendRawLine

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
	subs          map[*streamSubscriber]struct{}
	droppedEvents atomic.Uint64

	stderrMu  sync.Mutex
	stderrBuf bytes.Buffer

	readerDoneCh chan struct{}
	waitDone     chan struct{}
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
// event with text-only content and no CLI slash commands.
func ValidateStreamInputLine(line []byte) error {
	if len(line) == 0 {
		return fmt.Errorf("%w: empty line", ErrInvalidStreamInput)
	}
	if bytes.IndexByte(line, '\n') >= 0 || bytes.IndexByte(line, '\r') >= 0 {
		return fmt.Errorf("%w: input line must not contain newlines", ErrInvalidStreamInput)
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(line, &obj); err != nil {
		return fmt.Errorf("%w: malformed JSON: %v", ErrInvalidStreamInput, err)
	}
	rawEvent, ok := obj["event"]
	if !ok {
		return fmt.Errorf("%w: missing required \"event\" field", ErrInvalidStreamInput)
	}
	var eventName string
	if err := json.Unmarshal(rawEvent, &eventName); err != nil || strings.TrimSpace(eventName) == "" {
		return fmt.Errorf("%w: \"event\" must be a non-empty string", ErrInvalidStreamInput)
	}
	if eventName != "user" {
		return fmt.Errorf("%w: %q", ErrUnsupportedStreamEvent, eventName)
	}

	rawMsg, ok := obj["message"]
	if !ok {
		return fmt.Errorf("%w: user event missing \"message\" field", ErrInvalidStreamInput)
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(rawMsg, &msg); err != nil {
		return fmt.Errorf("%w: \"message\" must be an object", ErrInvalidStreamInput)
	}
	rawContent, ok := msg["content"]
	if !ok {
		return fmt.Errorf("%w: message missing \"content\" field", ErrInvalidStreamInput)
	}

	trimmedContent := bytes.TrimSpace(rawContent)
	if len(trimmedContent) == 0 {
		return fmt.Errorf("%w: message content is empty", ErrInvalidStreamInput)
	}

	switch trimmedContent[0] {
	case '"':
		var text string
		if err := json.Unmarshal(trimmedContent, &text); err != nil {
			return fmt.Errorf("%w: invalid content string: %v", ErrInvalidStreamInput, err)
		}
		return ValidateUserPrompt(text)
	case '[':
		var blocks []struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
		}
		if err := json.Unmarshal(trimmedContent, &blocks); err != nil {
			return fmt.Errorf("%w: invalid content block array: %v", ErrInvalidStreamInput, err)
		}
		if len(blocks) == 0 {
			return fmt.Errorf("%w: content block array is empty", ErrInvalidStreamInput)
		}
		firstNonEmpty := ""
		for i, blk := range blocks {
			if blk.Type != "text" {
				return fmt.Errorf("%w: content block %d has unsupported type %q (only \"text\" is allowed)", ErrInvalidStreamInput, i, blk.Type)
			}
			if blk.Text == nil {
				return fmt.Errorf("%w: content block %d missing \"text\" field", ErrInvalidStreamInput, i)
			}
			if firstNonEmpty == "" {
				if t := strings.TrimSpace(*blk.Text); t != "" {
					firstNonEmpty = t
				}
			}
		}
		if firstNonEmpty == "" {
			return fmt.Errorf("%w: content blocks contain no text", ErrInvalidStreamInput)
		}
		if strings.HasPrefix(firstNonEmpty, "/") {
			return fmt.Errorf("%w: %q", ErrSlashCommandInStream, firstToken(firstNonEmpty))
		}
		return nil
	default:
		return fmt.Errorf("%w: content must be a string or array of text blocks", ErrInvalidStreamInput)
	}
}

func firstToken(s string) string {
	if idx := strings.IndexAny(s, " \t"); idx > 0 {
		return s[:idx]
	}
	return s
}

// StartAgyStream spawns a warm `agy` subprocess configured for NDJSON
// stream-json input and output.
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
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		procCancel()
		return nil, fmt.Errorf("agy stream: creating stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		procCancel()
		return nil, fmt.Errorf("agy stream: creating stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		procCancel()
		return nil, fmt.Errorf("agy stream: starting %s: %w", cfg.Binary, err)
	}

	s := &AgyStreamSession{
		cfg:            cfg,
		command:        display,
		cmd:            cmd,
		stdin:          stdin,
		stdout:         stdout,
		stderr:         stderr,
		procCtx:        procCtx,
		procCancel:     procCancel,
		conversationID: cfg.ConversationID,
		subs:           make(map[*streamSubscriber]struct{}),
		readerDoneCh:   make(chan struct{}),
		waitDone:       make(chan struct{}),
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

	ioWG.Wait()
	err := s.cmd.Wait()
	s.mu.Lock()
	s.waitReturned = true
	s.waitErr = err
	s.mu.Unlock()
	close(watcherStop)
	<-watcherDone
}

func (s *AgyStreamSession) drainStderr() {
	buf := make([]byte, 4096)
	for {
		n, err := s.stderr.Read(buf)
		if n > 0 {
			s.stderrMu.Lock()
			rem := maxStderrBufferBytes - s.stderrBuf.Len()
			if rem > 0 {
				if n > rem {
					_, _ = s.stderrBuf.Write(buf[:rem])
				} else {
					_, _ = s.stderrBuf.Write(buf[:n])
				}
			}
			s.stderrMu.Unlock()
		}
		if err != nil {
			return
		}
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

func (s *AgyStreamSession) readStdout() {
	var exitErr error
	defer func() {
		s.mu.Lock()
		s.readerDone = true
		s.readerErr = exitErr
		pending := s.pendingResult
		s.pendingResult = nil
		s.mu.Unlock()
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
			s.handleEvent(ev)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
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

func (s *AgyStreamSession) handleEvent(ev StreamEvent) {
	var pending chan *AgyResultPayload

	s.mu.Lock()
	switch ev.Event {
	case StreamEventInit:
		s.initCount++
		if ev.Init != nil {
			cp := *ev.Init
			s.initPayload = &cp
		}
		if ev.ConversationID != "" {
			s.conversationID = ev.ConversationID
		}
	case StreamEventStepUpdate:
		if ev.StepUpdate != nil && ev.StepUpdate.ConversationID != "" && s.conversationID == "" {
			s.conversationID = ev.StepUpdate.ConversationID
		}
	case StreamEventResult:
		pending = s.pendingResult
		s.pendingResult = nil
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
}

// Subscribe returns a channel that receives live stream-json events and an
// unsubscribe function. Slow subscribers drop events instead of blocking the
// subprocess reader.
func (s *AgyStreamSession) Subscribe(bufferSize int) (<-chan StreamEvent, func()) {
	if bufferSize <= 0 {
		bufferSize = defaultSubscriberBuffer
	}
	ch := make(chan StreamEvent, bufferSize)
	sub := &streamSubscriber{ch: ch}

	s.subMu.Lock()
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
	if s.subsClosed {
		return
	}
	for sub := range s.subs {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- ev:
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
	return s.SendRawLine(ctx, line)
}

// SendRawLine validates a raw NDJSON input line before writing it to stdin and
// waits for the matching turn `result` event.
func (s *AgyStreamSession) SendRawLine(ctx context.Context, rawJSON []byte) (TurnResult, error) {
	if err := ValidateStreamInputLine(rawJSON); err != nil {
		return TurnResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return TurnResult{}, err
	}

	s.turnMu.Lock()
	defer s.turnMu.Unlock()

	resCh := make(chan *AgyResultPayload, 1)
	s.mu.Lock()
	if s.closed || s.readerDone {
		stderr := s.Stderr()
		s.mu.Unlock()
		if stderr != "" {
			return TurnResult{}, fmt.Errorf("%w: %s", ErrStreamClosed, stderr)
		}
		return TurnResult{}, ErrStreamClosed
	}
	s.pendingResult = resCh
	s.mu.Unlock()

	out := make([]byte, len(rawJSON)+1)
	copy(out, rawJSON)
	out[len(rawJSON)] = '\n'
	if _, err := s.stdin.Write(out); err != nil {
		s.clearPending(resCh)
		return TurnResult{}, fmt.Errorf("%w: writing to stdin: %v", ErrStreamClosed, err)
	}

	select {
	case res, ok := <-resCh:
		if !ok {
			return TurnResult{}, s.unexpectedEOFError()
		}
		return s.processResult(res)
	case <-ctx.Done():
		s.clearPending(resCh)
		// Abort the session so a late result from this turn cannot desync later turns.
		abortCtx, abortCancel := context.WithTimeout(context.Background(), defaultForceKillWait)
		defer abortCancel()
		_ = s.Close(abortCtx)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return TurnResult{}, fmt.Errorf("agy stream turn timed out: %w", inference.ErrTimeout)
		}
		return TurnResult{}, ctx.Err()
	}
}

func (s *AgyStreamSession) clearPending(target chan *AgyResultPayload) {
	s.mu.Lock()
	if s.pendingResult == target {
		s.pendingResult = nil
	}
	s.mu.Unlock()
}

func (s *AgyStreamSession) unexpectedEOFError() error {
	s.mu.Lock()
	rErr := s.readerErr
	s.mu.Unlock()
	stderr := s.Stderr()
	switch {
	case rErr != nil && stderr != "":
		return fmt.Errorf("%w: %v (stderr: %s)", ErrStreamProtocol, rErr, stderr)
	case rErr != nil:
		return rErr
	case stderr != "":
		return fmt.Errorf("%w: stream ended before result (stderr: %s)", ErrStreamClosed, stderr)
	default:
		return fmt.Errorf("%w: stream ended before result", ErrStreamClosed)
	}
}

func (s *AgyStreamSession) processResult(res *AgyResultPayload) (TurnResult, error) {
	if res == nil || strings.TrimSpace(res.Status) == "" {
		return TurnResult{}, fmt.Errorf("%w: result missing status field", ErrStreamProtocol)
	}
	if res.Status != "SUCCESS" {
		return TurnResult{
				ConversationID: res.ConversationID,
				Status:         res.Status,
				Response:       res.Response,
				RawResult:      res,
			}, &inference.AgyStatusError{
				Status:  res.Status,
				Message: res.Error,
			}
	}

	if strings.TrimSpace(res.ConversationID) == "" {
		return TurnResult{}, fmt.Errorf("%w: SUCCESS result missing conversation_id", ErrStreamProtocol)
	}
	if res.Usage == nil {
		return TurnResult{}, fmt.Errorf("%w: SUCCESS result missing usage", ErrStreamProtocol)
	}
	u := res.Usage
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.ThinkingTokens < 0 || u.CacheReadTokens < 0 {
		return TurnResult{}, fmt.Errorf("%w: negative token count in usage: %+v", ErrStreamProtocol, *u)
	}
	if u.TotalTokens != nil {
		want := u.InputTokens + u.OutputTokens
		if *u.TotalTokens < 0 || *u.TotalTokens != want {
			return TurnResult{}, fmt.Errorf("%w: inconsistent total_tokens %d (want %d)", ErrStreamProtocol, *u.TotalTokens, want)
		}
	}
	if math.IsNaN(res.DurationSeconds) || math.IsInf(res.DurationSeconds, 0) || res.DurationSeconds < 0 {
		return TurnResult{}, fmt.Errorf("%w: invalid duration_seconds %v", ErrStreamProtocol, res.DurationSeconds)
	}
	if res.NumTurns < 0 {
		return TurnResult{}, fmt.Errorf("%w: negative num_turns %d", ErrStreamProtocol, res.NumTurns)
	}
	if s.cfg.JSONSchema != "" {
		trimmed := bytes.TrimSpace(res.StructuredOutput)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return TurnResult{}, fmt.Errorf("%w: SUCCESS result missing structured_output for JSONSchema", ErrStreamProtocol)
		}
	}

	cumUsage := inference.Usage{
		InputTokens:     u.InputTokens,
		OutputTokens:    u.OutputTokens,
		ThinkingTokens:  u.ThinkingTokens,
		CacheReadTokens: u.CacheReadTokens,
		Source:          inference.UsageReported,
	}
	cumDur := time.Duration(math.Round(res.DurationSeconds * float64(time.Second)))

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conversationID != "" && res.ConversationID != s.conversationID {
		return TurnResult{}, fmt.Errorf("%w: conversation_id changed from %q to %q", ErrStreamProtocol, s.conversationID, res.ConversationID)
	}
	if s.hasCumulative {
		if cumUsage.InputTokens < s.prevUsage.InputTokens ||
			cumUsage.OutputTokens < s.prevUsage.OutputTokens ||
			cumUsage.ThinkingTokens < s.prevUsage.ThinkingTokens ||
			cumUsage.CacheReadTokens < s.prevUsage.CacheReadTokens {
			return TurnResult{}, fmt.Errorf("%w: cumulative usage decreased from %+v to %+v", ErrStreamProtocol, s.prevUsage, cumUsage)
		}
		if cumDur < s.prevDuration {
			return TurnResult{}, fmt.Errorf("%w: cumulative duration decreased from %v to %v", ErrStreamProtocol, s.prevDuration, cumDur)
		}
		if res.NumTurns < s.prevNumTurns {
			return TurnResult{}, fmt.Errorf("%w: cumulative num_turns decreased from %d to %d", ErrStreamProtocol, s.prevNumTurns, res.NumTurns)
		}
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
func (s *AgyStreamSession) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()

		_ = s.stdin.Close()

		waitCtx := ctx
		var cancel context.CancelFunc
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			waitCtx, cancel = context.WithTimeout(ctx, s.cfg.GracefulCloseTimeout)
			defer cancel()
		}

		select {
		case <-s.waitDone:
			s.procCancel()
			s.mu.Lock()
			s.closeErr = s.waitErr
			s.mu.Unlock()
			return
		case <-waitCtx.Done():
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
			select {
			case <-s.waitDone:
			case <-time.After(defaultForceKillWait):
				s.procCancel()
				s.mu.Lock()
				if !s.waitReturned {
					_ = killProcessGroup(pid)
				}
				s.mu.Unlock()
				<-s.waitDone
			}
		} else {
			s.procCancel()
			<-s.waitDone
		}

		s.procCancel()
		s.mu.Lock()
		s.closeErr = s.waitErr
		s.mu.Unlock()
	})
	return s.closeErr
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
	if s.initPayload == nil {
		return nil
	}
	cp := *s.initPayload
	if s.initPayload.Tools != nil {
		cp.Tools = append([]string(nil), s.initPayload.Tools...)
	}
	return &cp
}

// InitCount returns how many init events were received during this process.
func (s *AgyStreamSession) InitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initCount
}

// Stderr returns the retained stderr output captured from the subprocess.
func (s *AgyStreamSession) Stderr() string {
	s.stderrMu.Lock()
	defer s.stderrMu.Unlock()
	return strings.TrimSpace(s.stderrBuf.String())
}

// Command returns the redacted display command line used to start the session.
func (s *AgyStreamSession) Command() string {
	return s.command
}
