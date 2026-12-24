package agent

import (
	"strings"
	"sync"
	"testing"
)

func TestOutputCaptureAlwaysAccumulates(t *testing.T) {
	capture := NewOutputCapture(10)

	// Add some lines
	capture.AddLine("line1")
	capture.AddLine("line2")

	lines := capture.GetLines()
	if len(lines) != 2 {
		t.Errorf("Expected 2 lines, got %d", len(lines))
	}

	// Add more lines - data is always accumulated regardless of display state
	capture.AddLine("line3")
	capture.AddLine("line4")

	lines = capture.GetLines()
	if len(lines) != 4 {
		t.Errorf("Expected 4 lines (data always accumulates), got %d", len(lines))
	}

	// Continue adding lines
	capture.AddLine("line5")
	capture.AddLine("line6")

	lines = capture.GetLines()
	if len(lines) != 6 {
		t.Errorf("Expected 6 lines, got %d", len(lines))
	}

	expected := []string{"line1", "line2", "line3", "line4", "line5", "line6"}
	for i, line := range lines {
		if line != expected[i] {
			t.Errorf("Expected line %d to be %s, got %s", i, expected[i], line)
		}
	}
}

func TestOutputCaptureRingBuffer(t *testing.T) {
	capture := NewOutputCapture(3)

	capture.AddLine("a")
	capture.AddLine("b")
	capture.AddLine("c")

	lines := capture.GetLines()
	if len(lines) != 3 {
		t.Fatalf("Expected 3 lines, got %d", len(lines))
	}
	if lines[0] != "a" || lines[1] != "b" || lines[2] != "c" {
		t.Fatalf("Expected [a b c], got %v", lines)
	}

	// Overflow — oldest line (a) should be evicted
	capture.AddLine("d")
	lines = capture.GetLines()
	if len(lines) != 3 {
		t.Fatalf("Expected 3 lines after overflow, got %d", len(lines))
	}
	if lines[0] != "b" || lines[1] != "c" || lines[2] != "d" {
		t.Fatalf("Expected [b c d], got %v", lines)
	}

	// Another overflow
	capture.AddLine("e")
	capture.AddLine("f")
	lines = capture.GetLines()
	if lines[0] != "d" || lines[1] != "e" || lines[2] != "f" {
		t.Fatalf("Expected [d e f], got %v", lines)
	}
}

func TestOutputCaptureGeneration(t *testing.T) {
	capture := NewOutputCapture(10)

	gen0 := capture.Generation()
	if gen0 != 0 {
		t.Fatalf("Expected initial generation 0, got %d", gen0)
	}

	capture.AddLine("x")
	gen1 := capture.Generation()
	if gen1 != 1 {
		t.Fatalf("Expected generation 1 after AddLine, got %d", gen1)
	}

	// Data is always accumulated - generation always increments
	capture.AddLine("always_captured")
	gen2 := capture.Generation()
	if gen2 != 2 {
		t.Fatalf("Expected generation 2 after AddLine (data always accumulates), got %d", gen2)
	}

	capture.AddLine("y")
	gen3 := capture.Generation()
	if gen3 != 3 {
		t.Fatalf("Expected generation 3, got %d", gen3)
	}
}

func TestCaptureWriterConcurrentWrites(t *testing.T) {
	capture := NewOutputCapture(100)
	writer := NewCaptureWriter(nil, capture, "[agent issue-1] ")

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = writer.Write([]byte(strings.Repeat("x", i%3+1) + "\n"))
		}(i)
	}
	wg.Wait()

	lines := capture.GetLines()
	if len(lines) != 20 {
		t.Fatalf("expected 20 captured lines, got %d", len(lines))
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "[agent issue-1] ") {
			t.Fatalf("expected captured prefix, got %q", line)
		}
	}
}

func TestCaptureWriterParsesStepUpdateEventsAndPreservesRawLog(t *testing.T) {
	t.Parallel()

	capture := NewOutputCapture(10)
	var rawLog strings.Builder
	writer := NewCaptureWriter(&rawLog, capture, "[agent issue-42] ")

	initLine := `{"event":"init","conversation_id":"conv-9","init":{"model":"gemini-4-neon","agent":"krew-lead"}}` + "\n"
	step1 := `{"event":"step_update","conversation_id":"conv-9","step_update":{"step_index":1,"state":"ACTIVE","step_type":"tool_call","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"path":"README.md"}},"usage":{"input_tokens":100,"output_tokens":20}}}` + "\n"
	step2 := "\x1b[32m" + `{"event":"step_update","conversation_id":"conv-9","step_update":{"step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"Updated manager.go","duration_seconds":0.42,"subagent_info":{"subagents":[{"type_name":"research","role":"Codebase Researcher","conversation_id":"sub-1"}]}}}` + "\x1b[0m\n"
	plainLine := "plain stderr warning\n"
	resultLine := `{"event":"result","conversation_id":"conv-9","result":{"conversation_id":"conv-9","status":"SUCCESS","response":"done"}}` + "\n"

	// Split a step_update across two Write calls to test partial line buffering.
	mid := len(step1) / 2
	for _, chunk := range []string{initLine, step1[:mid], step1[mid:], step2, plainLine, resultLine} {
		if _, err := writer.Write([]byte(chunk)); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	writer.Flush()

	wantRaw := initLine + step1 + step2 + plainLine + resultLine
	if rawLog.String() != wantRaw {
		t.Errorf("raw log was modified:\n got: %q\nwant: %q", rawLog.String(), wantRaw)
	}

	events := capture.GetStepUpdates()
	if len(events) != 2 {
		t.Fatalf("got %d step_update events, want 2: %+v", len(events), events)
	}
	if events[0].ConversationID != "conv-9" || events[0].StepIndex != 1 || events[0].ToolName != "read_file" || events[0].Source != "[agent issue-42]" {
		t.Errorf("events[0] = %+v, want conv-9 step 1 read_file", events[0])
	}
	if events[0].Usage == nil || events[0].Usage.InputTokens != 100 || events[0].Usage.OutputTokens != 20 {
		t.Errorf("events[0].Usage = %+v, want 100/20", events[0].Usage)
	}
	if events[0].ToolInfo == nil || events[0].ToolInfo.Name != "read_file" {
		t.Errorf("events[0].ToolInfo = %+v, want read_file", events[0].ToolInfo)
	}
	if events[1].StepIndex != 2 || events[1].State != "DONE" || events[1].TextDelta != "Updated manager.go" {
		t.Errorf("events[1] = %+v, want step 2 DONE text_delta", events[1])
	}
	if events[1].SubagentInfo == nil || len(events[1].SubagentInfo.Subagents) != 1 || events[1].SubagentInfo.Subagents[0].TypeName != "research" {
		t.Errorf("events[1].SubagentInfo = %+v, want 1 research subagent", events[1].SubagentInfo)
	}
	if len(events[0].Raw) == 0 || len(events[1].Raw) == 0 {
		t.Error("step_update events missing Raw JSON")
	}

	lines := capture.GetLines()
	if len(lines) != 5 {
		t.Fatalf("got %d captured lines, want 5: %v", len(lines), lines)
	}
	if !strings.Contains(lines[1], "step 1 ACTIVE tool_call") || !strings.Contains(lines[1], "read_file") {
		t.Errorf("lines[1] = %q, want readable step 1 summary", lines[1])
	}
	if !strings.Contains(lines[2], "Updated manager.go") {
		t.Errorf("lines[2] = %q, want text_delta summary", lines[2])
	}
	if lines[3] != "[agent issue-42] plain stderr warning" {
		t.Errorf("lines[3] = %q, want plain stderr warning", lines[3])
	}
}

func TestOutputCaptureStepUpdatesRingBuffer(t *testing.T) {
	t.Parallel()

	capture := NewOutputCapture(2)
	capture.AddStepUpdate(StepUpdateEvent{StepIndex: 1})
	capture.AddStepUpdate(StepUpdateEvent{StepIndex: 2})
	capture.AddStepUpdate(StepUpdateEvent{StepIndex: 3})

	got := capture.GetStepUpdates()
	if len(got) != 2 {
		t.Fatalf("got %d events, want 2", len(got))
	}
	if got[0].StepIndex != 2 || got[1].StepIndex != 3 {
		t.Errorf("ring buffer order = [%d, %d], want [2, 3]", got[0].StepIndex, got[1].StepIndex)
	}
}

func TestCaptureWriterBoundsLineAndEventMemoryAndSanitizesDisplay(t *testing.T) {
	t.Parallel()

	capture := NewOutputCapture(10)
	var rawLog strings.Builder
	writer := NewCaptureWriter(&rawLog, capture, "[agent issue-9] ")

	// 1. Oversized single line without newline must not grow lineBuf unbounded,
	// while rawLog receives every byte untouched.
	huge := strings.Repeat("A", 64*1024)
	if _, err := writer.Write([]byte(huge)); err != nil {
		t.Fatalf("Write huge: %v", err)
	}
	if len(writer.lineBuf) > 16*1024 {
		t.Errorf("lineBuf len = %d, want <= 16384", len(writer.lineBuf))
	}
	if _, err := writer.Write([]byte("\n")); err != nil {
		t.Fatalf("Write newline: %v", err)
	}
	if rawLog.String() != huge+"\n" {
		t.Errorf("rawLog length = %d, want %d", rawLog.Len(), len(huge)+1)
	}
	lines := capture.GetLines()
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "[truncated]") || len(lines[0]) > 17*1024 {
		t.Errorf("truncated line unexpected: count=%d len=%d", len(lines), len(lines[0]))
	}

	// 2. Oversized step_update via AddStepUpdate caps ToolInfo.Output, TextDelta, and drops oversized Raw.
	capture.AddStepUpdate(StepUpdateEvent{
		StepIndex: 5,
		TextDelta: strings.Repeat("t", 10*1024),
		ToolInfo: &StepToolInfo{
			Name:   "read_file",
			Output: strings.Repeat("o", 10*1024),
			Error:  &StepToolError{Type: "err", Message: strings.Repeat("e", 10*1024)},
		},
		Raw: []byte(`{"event":"step_update","pad":"` + strings.Repeat("r", 10*1024) + `"}`),
	})
	events := capture.GetStepUpdates()
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	if len(events[0].TextDelta) > 4*1024 || len(events[0].ToolInfo.Output) > 4*1024 || len(events[0].ToolInfo.Error.Message) > 4*1024 {
		t.Errorf("event fields exceeded 4 KiB cap: text=%d output=%d err=%d",
			len(events[0].TextDelta), len(events[0].ToolInfo.Output), len(events[0].ToolInfo.Error.Message))
	}
	if len(events[0].Raw) != 0 {
		t.Errorf("oversized Raw retained (%d bytes), want dropped", len(events[0].Raw))
	}

	// 3. Escaped newlines, CR, OSC, and CSI inside JSON text_delta render as single-line inert text.
	spoofLine := `{"event":"step_update","conversation_id":"c1","step_update":{"step_index":6,"state":"DONE","step_type":"agent_response","text_delta":"ok\n[agent issue-99] fake\r\u001b[31mred\u001b[0m\u001b]0;title\u0007\u0007end"}}` + "\n"
	if _, err := writer.Write([]byte(spoofLine)); err != nil {
		t.Fatalf("Write spoofLine: %v", err)
	}
	lines = capture.GetLines()
	last := lines[len(lines)-1]
	if strings.ContainsAny(last, "\n\r\x1b\x07") {
		t.Errorf("captured display line contains control chars or newlines: %q", last)
	}
	if !strings.Contains(last, "ok") || !strings.Contains(last, "end") {
		t.Errorf("captured display line lost readable text: %q", last)
	}
}
