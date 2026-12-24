package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/jbrinkman/kairon/internal/planner"
)

const (
	maxCapturedLineBytes    = 16 * 1024
	maxStepUpdateFieldBytes = 4 * 1024
	maxStepUpdateRawBytes   = 8 * 1024
)

// StepUpdateUsage holds token counts reported in an agy stream-json step_update.
type StepUpdateUsage struct {
	InputTokens     int  `json:"input_tokens"`
	OutputTokens    int  `json:"output_tokens"`
	ThinkingTokens  int  `json:"thinking_tokens"`
	CacheReadTokens int  `json:"cache_read_tokens"`
	TotalTokens     *int `json:"total_tokens,omitempty"`
}

// StepToolError describes a tool failure reported inside tool_info.
type StepToolError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

// StepToolInfo captures a tool call's arguments, output, and optional error.
type StepToolInfo struct {
	Name       string          `json:"name,omitempty"`
	Parameters json.RawMessage `json:"parameters,omitempty"`
	Output     string          `json:"output,omitempty"`
	Error      *StepToolError  `json:"error,omitempty"`
}

// StepSubagentEntry describes one subagent started during a step.
type StepSubagentEntry struct {
	TypeName       string   `json:"type_name,omitempty"`
	Role           string   `json:"role,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	LogURI         string   `json:"log_uri,omitempty"`
	WorkspaceURIs  []string `json:"workspace_uris,omitempty"`
}

// StepSubagentInfo lists subagents started during a step.
type StepSubagentInfo struct {
	Subagents []StepSubagentEntry `json:"subagents,omitempty"`
}

// StepUpdateEvent is one structured `step_update` event parsed from
// `agy --output-format stream-json` NDJSON output.
type StepUpdateEvent struct {
	Source          string            `json:"source,omitempty"`
	ConversationID  string            `json:"conversation_id,omitempty"`
	StepIndex       int               `json:"step_index"`
	State           string            `json:"state,omitempty"`
	StepType        string            `json:"step_type,omitempty"`
	ToolName        string            `json:"tool_name,omitempty"`
	TextDelta       string            `json:"text_delta,omitempty"`
	DurationSeconds float64           `json:"duration_seconds,omitempty"`
	Usage           *StepUpdateUsage  `json:"usage,omitempty"`
	ToolInfo        *StepToolInfo     `json:"tool_info,omitempty"`
	SubagentInfo    *StepSubagentInfo `json:"subagent_info,omitempty"`
	Raw             json.RawMessage   `json:"raw,omitempty"`
}

// OutputCapture captures and stores agent output with ANSI stripping,
// single-line sanitization, bounded memory, and structured agy `step_update` events.
// Uses index-based ring buffers to avoid O(n) slice shifting on every entry.
//
// OutputCapture ALWAYS accumulates data regardless of display state.
// Data accumulation is never suspended - only display can be controlled separately.
type OutputCapture struct {
	mu         sync.RWMutex
	buffer     []string
	maxSize    int
	head       int // next write position for lines
	count      int // number of valid line entries (<= maxSize)
	events     []StepUpdateEvent
	eventHead  int // next write position for step_update events
	eventCount int // number of valid event entries (<= maxSize)
	gen        atomic.Uint64
}

// NewOutputCapture creates a new output capture with specified buffer size.
func NewOutputCapture(maxSize int) *OutputCapture {
	if maxSize <= 0 {
		maxSize = 1
	}
	return &OutputCapture{
		buffer:  make([]string, maxSize),
		events:  make([]StepUpdateEvent, maxSize),
		maxSize: maxSize,
	}
}

// AddLine adds a bounded line to the ring buffer, stripping ANSI sequences.
func (oc *OutputCapture) AddLine(line string) {
	oc.mu.Lock()
	defer oc.mu.Unlock()

	clean := truncateUTF8(planner.StripANSI(line), maxCapturedLineBytes)
	oc.buffer[oc.head] = clean
	oc.head = (oc.head + 1) % oc.maxSize
	if oc.count < oc.maxSize {
		oc.count++
	}
	oc.gen.Add(1)
}

// AddStepUpdate adds a bounded structured agy step_update event to the ring buffer.
func (oc *OutputCapture) AddStepUpdate(ev StepUpdateEvent) {
	oc.mu.Lock()
	defer oc.mu.Unlock()

	oc.events[oc.eventHead] = boundStepUpdateEvent(ev)
	oc.eventHead = (oc.eventHead + 1) % oc.maxSize
	if oc.eventCount < oc.maxSize {
		oc.eventCount++
	}
	oc.gen.Add(1)
}

// Generation returns the current generation counter (lock-free).
// Callers can compare against a previous value to detect new data.
func (oc *OutputCapture) Generation() uint64 {
	return oc.gen.Load()
}

// GetLines returns a copy of all captured lines in chronological order.
func (oc *OutputCapture) GetLines() []string {
	oc.mu.RLock()
	defer oc.mu.RUnlock()

	if oc.count == 0 {
		return nil
	}

	result := make([]string, oc.count)
	if oc.count < oc.maxSize {
		// Buffer not yet full — entries are 0..count-1
		copy(result, oc.buffer[:oc.count])
	} else {
		// Buffer full — oldest entry is at head, wrap around
		n := copy(result, oc.buffer[oc.head:oc.maxSize])
		copy(result[n:], oc.buffer[:oc.head])
	}
	return result
}

// GetStepUpdates returns a copy of all captured structured step_update events
// in chronological order.
func (oc *OutputCapture) GetStepUpdates() []StepUpdateEvent {
	oc.mu.RLock()
	defer oc.mu.RUnlock()

	if oc.eventCount == 0 {
		return nil
	}

	result := make([]StepUpdateEvent, oc.eventCount)
	if oc.eventCount < oc.maxSize {
		copy(result, oc.events[:oc.eventCount])
	} else {
		n := copy(result, oc.events[oc.eventHead:oc.maxSize])
		copy(result[n:], oc.events[:oc.eventHead])
	}
	return result
}

type agyStreamEnvelope struct {
	Event          string           `json:"event"`
	ConversationID string           `json:"conversation_id,omitempty"`
	StepUpdate     *StepUpdateEvent `json:"step_update,omitempty"`
}

func (oc *OutputCapture) stripANSI(s string) string {
	return planner.StripANSI(s)
}

func sanitizeSingleLine(s string) string {
	s = planner.StripANSI(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\r', '\n', '\t':
			b.WriteByte(' ')
		default:
			if unicode.IsControl(r) {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func boundStepUpdateEvent(ev StepUpdateEvent) StepUpdateEvent {
	ev.TextDelta = truncateUTF8(ev.TextDelta, maxStepUpdateFieldBytes)
	if ev.ToolInfo != nil {
		ti := *ev.ToolInfo
		ti.Output = truncateUTF8(ti.Output, maxStepUpdateFieldBytes)
		if len(ti.Parameters) > maxStepUpdateFieldBytes {
			ti.Parameters = nil
		}
		if ti.Error != nil {
			te := *ti.Error
			te.Message = truncateUTF8(te.Message, maxStepUpdateFieldBytes)
			ti.Error = &te
		}
		ev.ToolInfo = &ti
	}
	if len(ev.Raw) > maxStepUpdateRawBytes {
		ev.Raw = nil
	}
	return ev
}

// parseStepUpdateLine decodes one NDJSON line emitted by `agy --output-format stream-json`.
// It returns ok=true only for valid `step_update` lines carrying a step_update payload.
func parseStepUpdateLine(rawLine, source string) (StepUpdateEvent, bool) {
	trimmed := strings.TrimSpace(rawLine)
	if !strings.HasPrefix(trimmed, "{") {
		return StepUpdateEvent{}, false
	}
	var env agyStreamEnvelope
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(&env); err != nil {
		return StepUpdateEvent{}, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return StepUpdateEvent{}, false
	}
	if env.Event != "step_update" || env.StepUpdate == nil {
		return StepUpdateEvent{}, false
	}
	ev := *env.StepUpdate
	if ev.ConversationID == "" {
		ev.ConversationID = env.ConversationID
	}
	ev.Source = strings.TrimSpace(source)
	if len(trimmed) <= maxStepUpdateRawBytes {
		ev.Raw = append(json.RawMessage(nil), []byte(trimmed)...)
	}
	return boundStepUpdateEvent(ev), true
}

// formatStepUpdateLine builds a readable, single-line inert plain-text summary
// of a step_update event for OutputCapture's line buffer.
func formatStepUpdateLine(ev StepUpdateEvent) string {
	var header []string
	header = append(header, fmt.Sprintf("step %d", ev.StepIndex))
	if s := sanitizeSingleLine(ev.State); s != "" {
		header = append(header, s)
	}
	if s := sanitizeSingleLine(ev.StepType); s != "" {
		header = append(header, s)
	}
	prefix := "[" + strings.Join(header, " ") + "]"
	if s := sanitizeSingleLine(ev.TextDelta); s != "" {
		return prefix + " " + s
	}
	if s := sanitizeSingleLine(ev.ToolName); s != "" {
		return prefix + " " + s
	}
	return prefix
}

// CaptureWriter wraps an optional writer to capture output lines and parse
// agy NDJSON `step_update` events into OutputCapture.
type CaptureWriter struct {
	mu            sync.Mutex
	writer        io.Writer
	capture       *OutputCapture
	lineBuf       []byte
	lineTruncated bool
	prefix        string
}

// NewCaptureWriter creates a writer that captures output while preserving existing behavior.
func NewCaptureWriter(writer io.Writer, capture *OutputCapture, prefix string) *CaptureWriter {
	return &CaptureWriter{
		writer:  writer,
		capture: capture,
		lineBuf: make([]byte, 0, 256),
		prefix:  prefix,
	}
}

// Write implements io.Writer, capturing bounded lines and structured step_update
// events while delegating untouched raw bytes to the wrapped writer.
func (cw *CaptureWriter) Write(p []byte) (int, error) {
	cw.mu.Lock()
	defer cw.mu.Unlock()

	if cw.writer != nil {
		n, err := cw.writer.Write(p)
		if err != nil {
			return n, err
		}
	}

	for _, chunk := range bytes.SplitAfter(p, []byte("\n")) {
		if len(chunk) == 0 {
			continue
		}
		hasNewline := chunk[len(chunk)-1] == '\n'
		payload := chunk
		if hasNewline {
			payload = bytes.TrimSuffix(chunk, []byte("\n"))
		}
		if remaining := maxCapturedLineBytes - len(cw.lineBuf); remaining > 0 {
			if len(payload) > remaining {
				cw.lineBuf = append(cw.lineBuf, payload[:remaining]...)
				cw.lineTruncated = true
			} else {
				cw.lineBuf = append(cw.lineBuf, payload...)
			}
		} else if len(payload) > 0 {
			cw.lineTruncated = true
		}
		if hasNewline {
			cw.recordLineLocked(cw.lineBuf, cw.lineTruncated)
			cw.lineBuf = cw.lineBuf[:0]
			cw.lineTruncated = false
		}
	}

	return len(p), nil
}

// Flush captures any trailing partial line that did not end with a newline.
func (cw *CaptureWriter) Flush() {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	if len(cw.lineBuf) == 0 && !cw.lineTruncated {
		return
	}
	cw.recordLineLocked(cw.lineBuf, cw.lineTruncated)
	cw.lineBuf = cw.lineBuf[:0]
	cw.lineTruncated = false
}

func (cw *CaptureWriter) recordLineLocked(line []byte, truncated bool) {
	if cw.capture == nil {
		return
	}
	if truncated {
		const suffix = " [truncated]"
		bodyBudget := maxCapturedLineBytes - len(cw.prefix) - len(suffix)
		body := sanitizeSingleLine(string(bytes.TrimSuffix(line, []byte("\r"))))
		if bodyBudget > 0 {
			body = truncateUTF8(body, bodyBudget)
		} else {
			body = ""
		}
		cw.capture.AddLine(cw.prefix + body + suffix)
		return
	}
	clean := cw.capture.stripANSI(string(bytes.TrimSuffix(line, []byte("\r"))))
	if ev, ok := parseStepUpdateLine(clean, cw.prefix); ok {
		cw.capture.AddStepUpdate(ev)
		cw.capture.AddLine(cw.prefix + formatStepUpdateLine(ev))
		return
	}
	cw.capture.AddLine(cw.prefix + string(line))
}
