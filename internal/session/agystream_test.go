package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jbrinkman/kairon/internal/inference"
)

// TestHelperProcess acts as a cross-platform fake `agy` CLI subprocess for
// stream-json tests. It is skipped unless GO_WANT_AGY_STREAM_HELPER=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_AGY_STREAM_HELPER") != "1" {
		return
	}
	mode := os.Getenv("AGY_HELPER_MODE")
	args := helperArgsAfterSeparator(os.Args)
	recDir := os.Getenv("AGY_HELPER_REC_DIR")
	if recDir != "" {
		_ = os.WriteFile(filepath.Join(recDir, "argv"), []byte(strings.Join(args, "\n")+"\n"), 0o600)
	}

	convID := flagValue(args, "--conversation")
	if convID == "" {
		convID = "conv-warm-1"
	}

	switch mode {
	case "ignore_eof":
		emitJSON(map[string]any{
			"event":           "init",
			"conversation_id": convID,
			"init": map[string]any{
				"cwd":             mustGetwd(),
				"tools":           []string{"run_command"},
				"permission_mode": "request-review",
			},
		})
		// Drain stdin and stay alive until killed so Close timeout escalation is tested.
		_, _ = io.Copy(io.Discard, os.Stdin)
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "init_error":
		fmt.Fprintln(os.Stderr, "fake startup boom")
		os.Exit(1)

	case "never_read_stdin":
		emitJSON(map[string]any{
			"event":           "init",
			"conversation_id": convID,
			"init":            map[string]any{"cwd": mustGetwd()},
		})
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "init_mismatch_conv":
		emitJSON(map[string]any{
			"event":           "init",
			"conversation_id": "conv-wrong",
			"init":            map[string]any{"cwd": mustGetwd()},
		})
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "escaped_descendant":
		if handleEscapedDescendant(convID, recDir, false) {
			os.Exit(0)
		}
		os.Exit(1)

	case "escaped_descendant_exit_on_turn":
		if handleEscapedDescendant(convID, recDir, true) {
			os.Exit(0)
		}
		os.Exit(1)

	case "escaped_holder":
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "unsolicited_result":
		emitJSON(map[string]any{
			"event":           "init",
			"conversation_id": convID,
			"init":            map[string]any{"cwd": mustGetwd()},
		})
		emitJSON(map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id":  convID,
				"status":           "SUCCESS",
				"response":         "unsolicited",
				"duration_seconds": 0.2,
				"num_turns":        1,
				"usage": map[string]any{
					"input_tokens":      10,
					"output_tokens":     5,
					"thinking_tokens":   0,
					"cache_read_tokens": 0,
					"total_tokens":      15,
				},
			},
		})
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "stray_result_on_eof":
		emitJSON(map[string]any{
			"event":           "init",
			"conversation_id": convID,
			"init":            map[string]any{"cwd": mustGetwd()},
		})
		_, _ = io.Copy(io.Discard, os.Stdin)
		emitJSON(map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id":  convID,
				"status":           "SUCCESS",
				"response":         "stray-eof",
				"duration_seconds": 0.1,
				"num_turns":        1,
				"usage": map[string]any{
					"input_tokens":      5,
					"output_tokens":     5,
					"thinking_tokens":   0,
					"cache_read_tokens": 0,
					"total_tokens":      10,
				},
			},
		})
		os.Exit(0)

	case "stdout_eof_stays_alive":
		emitJSON(map[string]any{
			"event":           "init",
			"conversation_id": convID,
			"init":            map[string]any{"cwd": mustGetwd()},
		})
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		_ = os.Stdout.Close()
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}

	// Emit init at stream start (normal agy stream-json behavior).
	emitJSON(map[string]any{
		"event":           "init",
		"conversation_id": convID,
		"init": map[string]any{
			"cwd":             mustGetwd(),
			"tools":           []string{"run_command", "write_to_file"},
			"permission_mode": "request-review",
			"model":           flagValue(args, "--model"),
			"agent":           flagValue(args, "--agent"),
		},
	})

	reader := bufio.NewReader(os.Stdin)
	turn := 0
	totalIn, totalOut, totalThink, totalCache := 0, 0, 0, 0
	totalDur := 0.0

	for {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			os.Exit(2)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if errors.Is(err, io.EOF) {
				os.Exit(0)
			}
			continue
		}
		if recDir != "" {
			f, openErr := os.OpenFile(filepath.Join(recDir, "stdin.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if openErr == nil {
				_, _ = f.WriteString(trimmed + "\n")
				_ = f.Close()
			}
		}

		var msg map[string]any
		if jsonErr := json.Unmarshal([]byte(trimmed), &msg); jsonErr != nil {
			fmt.Fprintln(os.Stderr, "invalid json input")
			os.Exit(1)
		}
		turn++

		switch mode {
		case "error_status":
			emitJSON(map[string]any{
				"event": "result",
				"result": map[string]any{
					"conversation_id": convID,
					"status":          "ERROR",
					"response":        "",
					"error":           "unknown model slug",
					"duration_seconds": 0.1,
					"num_turns":       turn,
					"usage": map[string]any{
						"input_tokens":      0,
						"output_tokens":     0,
						"thinking_tokens":   0,
						"cache_read_tokens": 0,
						"total_tokens":      0,
					},
				},
			})
			continue

		case "bad_negative_tokens":
			emitJSON(map[string]any{
				"event": "result",
				"result": map[string]any{
					"conversation_id":  convID,
					"status":           "SUCCESS",
					"response":         "bad",
					"duration_seconds": 0.5,
					"num_turns":        turn,
					"usage": map[string]any{
						"input_tokens":      -1,
						"output_tokens":     5,
						"thinking_tokens":   0,
						"cache_read_tokens": 0,
					},
				},
			})
			continue

		case "bad_total_tokens":
			emitJSON(map[string]any{
				"event": "result",
				"result": map[string]any{
					"conversation_id":  convID,
					"status":           "SUCCESS",
					"response":         "bad",
					"duration_seconds": 0.5,
					"num_turns":        turn,
					"usage": map[string]any{
						"input_tokens":      10,
						"output_tokens":     5,
						"thinking_tokens":   0,
						"cache_read_tokens": 0,
						"total_tokens":      999,
					},
				},
			})
			continue

		case "decreasing_counters":
			inTok := 100
			if turn == 2 {
				inTok = 50
			}
			emitJSON(map[string]any{
				"event": "result",
				"result": map[string]any{
					"conversation_id":  convID,
					"status":           "SUCCESS",
					"response":         fmt.Sprintf("turn-%d", turn),
					"duration_seconds": float64(turn),
					"num_turns":        turn,
					"usage": map[string]any{
						"input_tokens":      inTok,
						"output_tokens":     10,
						"thinking_tokens":   0,
						"cache_read_tokens": 0,
						"total_tokens":      inTok + 10,
					},
				},
			})
			continue

		case "large_line":
			big := strings.Repeat("x", 150*1024)
			emitJSON(map[string]any{
				"event": "step_update",
				"step_update": map[string]any{
					"conversation_id": convID,
					"step_index":      1,
					"state":           "ACTIVE",
					"step_type":       "agent_response",
					"text_delta":      big,
				},
			})
			emitJSON(map[string]any{
				"event": "result",
				"result": map[string]any{
					"conversation_id":  convID,
					"status":           "SUCCESS",
					"response":         big,
					"duration_seconds": 0.4,
					"num_turns":        turn,
					"usage": map[string]any{
						"input_tokens":      10,
						"output_tokens":     20,
						"thinking_tokens":   0,
						"cache_read_tokens": 0,
						"total_tokens":      30,
					},
				},
			})
			continue

		case "crash_mid_turn":
			fmt.Fprintln(os.Stderr, "fake crash stderr detail")
			os.Exit(3)

		case "hang_mid_turn":
			time.Sleep(10 * time.Second)
			os.Exit(0)

		case "malformed_stdout":
			_, _ = os.Stdout.WriteString("{not valid json\n")
			time.Sleep(30 * time.Second)
			os.Exit(0)

		case "oversized_stdout":
			chunk := strings.Repeat("a", 64*1024)
			for i := 0; i < (16*1024*1024)/(64*1024)+2; i++ {
				_, _ = os.Stdout.WriteString(chunk)
			}
			_, _ = os.Stdout.WriteString("\n")
			time.Sleep(30 * time.Second)
			os.Exit(0)

		case "duplicate_init":
			emitJSON(map[string]any{
				"event":           "init",
				"conversation_id": "conv-switched",
				"init":            map[string]any{"cwd": mustGetwd()},
			})
			time.Sleep(30 * time.Second)
			os.Exit(0)

		case "error_then_success":
			if turn == 1 {
				emitJSON(map[string]any{
					"event": "result",
					"result": map[string]any{
						"conversation_id":  convID,
						"status":           "ERROR",
						"response":         "",
						"error":            "transient tool failure",
						"duration_seconds": 1.0,
						"num_turns":        1,
						"usage": map[string]any{
							"input_tokens":      100,
							"output_tokens":     20,
							"thinking_tokens":   5,
							"cache_read_tokens": 10,
							"total_tokens":      120,
						},
					},
				})
			} else {
				emitJSON(map[string]any{
					"event": "result",
					"result": map[string]any{
						"conversation_id":  convID,
						"status":           "SUCCESS",
						"response":         "recovered",
						"duration_seconds": 1.5,
						"num_turns":        2,
						"usage": map[string]any{
							"input_tokens":      150,
							"output_tokens":     30,
							"thinking_tokens":   8,
							"cache_read_tokens": 12,
							"total_tokens":      180,
						},
					},
				})
			}
			continue

		case "error_nil_usage_then_success":
			if turn == 1 {
				emitJSON(map[string]any{
					"event": "result",
					"result": map[string]any{
						"conversation_id":  convID,
						"status":           "ERROR",
						"response":         "",
						"error":            "early error",
						"duration_seconds": 0,
						"num_turns":        0,
					},
				})
			} else {
				emitJSON(map[string]any{
					"event": "result",
					"result": map[string]any{
						"conversation_id":  convID,
						"status":           "SUCCESS",
						"response":         "ok",
						"duration_seconds": 0.5,
						"num_turns":        1,
						"usage": map[string]any{
							"input_tokens":      40,
							"output_tokens":     10,
							"thinking_tokens":   0,
							"cache_read_tokens": 0,
							"total_tokens":      50,
						},
					},
				})
			}
			continue

		case "error_nil_usage_decreasing_dur_turns":
			if turn == 1 {
				emitJSON(map[string]any{
					"event": "result",
					"result": map[string]any{
						"conversation_id":  convID,
						"status":           "ERROR",
						"response":         "",
						"error":            "early error",
						"duration_seconds": 1.0,
						"num_turns":        1,
					},
				})
			} else {
				emitJSON(map[string]any{
					"event": "result",
					"result": map[string]any{
						"conversation_id":  convID,
						"status":           "SUCCESS",
						"response":         "bad-regress",
						"duration_seconds": 0.5,
						"num_turns":        0,
						"usage": map[string]any{
							"input_tokens":      40,
							"output_tokens":     10,
							"thinking_tokens":   0,
							"cache_read_tokens": 0,
							"total_tokens":      50,
						},
					},
				})
			}
			continue

		case "overflow_duration":
			emitJSON(map[string]any{
				"event": "result",
				"result": map[string]any{
					"conversation_id":  convID,
					"status":           "SUCCESS",
					"response":         "overflow",
					"duration_seconds": 1e10,
					"num_turns":        turn,
					"usage": map[string]any{
						"input_tokens":      10,
						"output_tokens":     5,
						"thinking_tokens":   0,
						"cache_read_tokens": 0,
						"total_tokens":      15,
					},
				},
			})
			continue

		case "chatty_stderr_crash":
			line := strings.Repeat("x", 1023) + "\n"
			for i := 0; i < 70; i++ {
				_, _ = os.Stderr.WriteString(line)
			}
			_, _ = os.Stderr.WriteString("FINAL_BOOM_SENTINEL\n")
			os.Exit(3)
		}

		// Default warm multi-turn mode with step_update coverage.
		stepIn, stepOut, stepThink, stepCache := 100*turn, 20*turn, 5*turn, 10*turn
		stepDur := 0.5 * float64(turn)
		totalIn += stepIn
		totalOut += stepOut
		totalThink += stepThink
		totalCache += stepCache
		totalDur += stepDur

		emitJSON(map[string]any{
			"event": "step_update",
			"step_update": map[string]any{
				"conversation_id": convID,
				"step_index":      turn*10 + 1,
				"state":           "ACTIVE",
				"step_type":       "agent_response",
				"text_delta":      fmt.Sprintf("chunk-%d-", turn),
			},
		})
		emitJSON(map[string]any{
			"event": "step_update",
			"step_update": map[string]any{
				"conversation_id": convID,
				"step_index":      turn*10 + 2,
				"state":           "DONE",
				"step_type":       "tool",
				"tool_name":       "run_command",
				"tool_info": map[string]any{
					"name":       "run_command",
					"parameters": map[string]any{"CommandLine": "echo hi"},
					"output":     "hi\n",
				},
				"subagent_info": map[string]any{
					"subagents": []map[string]any{
						{
							"type_name":       "research",
							"role":            "Code Reader",
							"conversation_id": "sub-1",
							"log_uri":         "file:///tmp/sub.log",
							"workspace_uris":  []string{"file:///tmp/ws"},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":      stepIn,
					"output_tokens":     stepOut,
					"thinking_tokens":   stepThink,
					"cache_read_tokens": stepCache,
					"total_tokens":      stepIn + stepOut,
				},
			},
		})
		emitJSON(map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id":  convID,
				"status":           "SUCCESS",
				"response":         fmt.Sprintf("reply-%d", turn),
				"duration_seconds": totalDur,
				"num_turns":        turn,
				"usage": map[string]any{
					"input_tokens":      totalIn,
					"output_tokens":     totalOut,
					"thinking_tokens":   totalThink,
					"cache_read_tokens": totalCache,
					"total_tokens":      totalIn + totalOut,
				},
			},
		})

		if errors.Is(err, io.EOF) {
			os.Exit(0)
		}
	}
}

func helperArgsAfterSeparator(all []string) []string {
	for i, a := range all {
		if a == "--" {
			return all[i+1:]
		}
	}
	return nil
}

func flagValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func mustGetwd() string {
	wd, _ := os.Getwd()
	return wd
}

func emitJSON(v any) {
	b, _ := json.Marshal(v)
	_, _ = os.Stdout.Write(append(b, '\n'))
}

func installFakeAgyStream(t *testing.T, mode string) string {
	t.Helper()
	recDir := t.TempDir()
	orig := newAgyStreamCommand
	newAgyStreamCommand = func(ctx context.Context, binary string, args []string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=TestHelperProcess", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = append(os.Environ(),
			"GO_WANT_AGY_STREAM_HELPER=1",
			"AGY_HELPER_MODE="+mode,
			"AGY_HELPER_REC_DIR="+recDir,
		)
		return cmd
	}
	t.Cleanup(func() { newAgyStreamCommand = orig })
	return recDir
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func TestAgyStreamArgs(t *testing.T) {
	args, display := AgyStreamArgs(AgyStreamConfig{
		ConversationID: "conv-99",
		Model:          "gemini-4-neon-high",
		Effort:         "high",
		Agent:          "backend-lead",
		JSONSchema:     `{"type":"object"}`,
	})
	want := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--conversation", "conv-99",
		"--model", "gemini-4-neon-high",
		"--effort", "high",
		"--agent", "backend-lead",
		"--json-schema", `{"type":"object"}`,
	}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args mismatch:\ngot:  %q\nwant: %q", args, want)
	}
	for _, a := range args {
		if a == "-p" || a == "--print" || a == "--prompt" {
			t.Fatalf("stream-json args must never include %s: %v", a, args)
		}
	}
	if !strings.Contains(display, "--conversation conv-99") || !strings.Contains(display, "<schema>") {
		t.Fatalf("unexpected display command: %q", display)
	}
}

func TestAgyStreamWarmMultiTurnAndDeltaMath(t *testing.T) {
	recDir := installFakeAgyStream(t, "normal")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartAgyStream(ctx, AgyStreamConfig{
		Model:  "gemini-4-neon-high",
		Effort: "high",
		Agent:  "backend-lead",
	})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}

	evCh, unsub := sess.Subscribe(64)
	defer unsub()

	var (
		mu         sync.Mutex
		initEvents int
		stepEvents int
		resEvents  int
		doneCh     = make(chan struct{})
	)
	go func() {
		defer close(doneCh)
		for ev := range evCh {
			mu.Lock()
			switch ev.Event {
			case StreamEventInit:
				initEvents++
			case StreamEventStepUpdate:
				stepEvents++
			case StreamEventResult:
				resEvents++
			}
			mu.Unlock()
		}
	}()

	prompts := []string{"first prompt", "second prompt", "third prompt"}
	for i, prompt := range prompts {
		turn := i + 1
		res, err := sess.SendTurn(ctx, prompt)
		if err != nil {
			t.Fatalf("turn %d failed: %v", turn, err)
		}
		if res.ConversationID != "conv-warm-1" {
			t.Fatalf("turn %d conversation_id=%q, want conv-warm-1", turn, res.ConversationID)
		}
		if res.Response != fmt.Sprintf("reply-%d", turn) {
			t.Fatalf("turn %d response=%q, want reply-%d", turn, res.Response, turn)
		}
		if res.NumTurns != turn || res.TurnIndex != turn {
			t.Fatalf("turn %d NumTurns=%d TurnIndex=%d", turn, res.NumTurns, res.TurnIndex)
		}
		if res.TurnUsage.InputTokens != 100*turn || res.TurnUsage.OutputTokens != 20*turn {
			t.Fatalf("turn %d TurnUsage=%+v, want in=%d out=%d", turn, res.TurnUsage, 100*turn, 20*turn)
		}
		if res.TurnUsage.ThinkingTokens != 5*turn || res.TurnUsage.CacheReadTokens != 10*turn {
			t.Fatalf("turn %d TurnUsage think/cache=%+v", turn, res.TurnUsage)
		}
		if res.TurnUsage.Source != inference.UsageReported || res.CumulativeUsage.Source != inference.UsageReported {
			t.Fatalf("turn %d usage source must be reported", turn)
		}
		wantCumIn := 100 * (turn * (turn + 1) / 2)
		if res.CumulativeUsage.InputTokens != wantCumIn {
			t.Fatalf("turn %d CumulativeUsage.InputTokens=%d, want %d", turn, res.CumulativeUsage.InputTokens, wantCumIn)
		}
		wantTurnDur := time.Duration(500*turn) * time.Millisecond
		if res.TurnDuration != wantTurnDur {
			t.Fatalf("turn %d TurnDuration=%v, want %v", turn, res.TurnDuration, wantTurnDur)
		}
	}

	if err := sess.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	<-doneCh

	mu.Lock()
	defer mu.Unlock()
	if initEvents != 1 || resEvents != 3 || stepEvents != 6 {
		t.Fatalf("event counts init=%d step=%d result=%d, want 1/6/3", initEvents, stepEvents, resEvents)
	}
	if sess.InitCount() != 1 {
		t.Fatalf("InitCount=%d, want 1", sess.InitCount())
	}
	if got := len(readLines(t, filepath.Join(recDir, "stdin.log"))); got != 3 {
		t.Fatalf("stdin lines=%d, want 3", got)
	}
}

func TestAgyStreamResumeConversationID(t *testing.T) {
	recDir := installFakeAgyStream(t, "normal")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartAgyStream(ctx, AgyStreamConfig{
		ConversationID: "conv-resume-42",
		Model:          "gemini-4-neon-high",
		Effort:         "medium",
		Agent:          "backend-lead",
	})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(ctx)

	res, err := sess.SendTurn(ctx, "continue our chat")
	if err != nil {
		t.Fatalf("SendTurn: %v", err)
	}
	if res.ConversationID != "conv-resume-42" {
		t.Fatalf("got conversation_id %q, want conv-resume-42", res.ConversationID)
	}
	argv := strings.Join(readLines(t, filepath.Join(recDir, "argv")), " ")
	if !strings.Contains(argv, "--conversation conv-resume-42") {
		t.Fatalf("missing --conversation flag in argv: %q", argv)
	}
}

func TestAgyStreamRejectsBadInputsBeforeWrite(t *testing.T) {
	recDir := installFakeAgyStream(t, "normal")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartAgyStream(ctx, AgyStreamConfig{})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(ctx)

	badRaw := []struct {
		name string
		line string
		want error
	}{
		{"empty", "", ErrInvalidStreamInput},
		{"newline", `{"event":"user","message":{"content":"hi"}}` + "\n", ErrInvalidStreamInput},
		{"bad_json", "{nope", ErrInvalidStreamInput},
		{"missing_event", `{"message":{"content":"hi"}}`, ErrInvalidStreamInput},
		{"control_request", `{"event":"control_request","id":"1"}`, ErrUnsupportedStreamEvent},
		{"control_response", `{"event":"control_response","id":"1"}`, ErrUnsupportedStreamEvent},
		{"unknown_event", `{"event":"future_thing"}`, ErrUnsupportedStreamEvent},
		{"non_text_block", `{"event":"user","message":{"content":[{"type":"image","url":"x"}]}}`, ErrInvalidStreamInput},
		{"slash_model", `{"event":"user","message":{"content":"/model"}}`, ErrSlashCommandInStream},
		{"slash_usage_block", `{"event":"user","message":{"content":[{"type":"text","text":" /usage "}]}}`, ErrSlashCommandInStream},
		{"duplicate_top_key", `{"event":"user","event":"control_request","message":{"content":"hi"}}`, ErrInvalidStreamInput},
		{"duplicate_msg_key", `{"event":"user","message":{"content":"hi","content":"/model"}}`, ErrInvalidStreamInput},
		{"unknown_top_field", `{"event":"user","extra":1,"message":{"content":"hi"}}`, ErrInvalidStreamInput},
		{"unknown_msg_field", `{"event":"user","message":{"content":"hi","extra":1}}`, ErrInvalidStreamInput},
		{"unknown_block_field", `{"event":"user","message":{"content":[{"type":"text","text":"hi","extra":1}]}}`, ErrInvalidStreamInput},
		{"case_folded_key", `{"Event":"user","message":{"content":"hi"}}`, ErrInvalidStreamInput},
		{"trailing_json", `{"event":"user","message":{"content":"hi"}}{"event":"user","message":{"content":"bye"}}`, ErrInvalidStreamInput},
		{"oversized_raw_line", `{"event":"user","message":{"content":"` + strings.Repeat("x", maxStreamLineBytes+1) + `"}}`, ErrInvalidStreamInput},
	}

	for _, tc := range badRaw {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := sess.SendRawLine(ctx, []byte(tc.line)); !errors.Is(err, tc.want) {
				t.Fatalf("SendRawLine(%s) err=%v, want %v", tc.name, err, tc.want)
			}
		})
	}

	if _, err := sess.SendTurn(ctx, "   "); !errors.Is(err, ErrInvalidStreamInput) {
		t.Fatalf("empty prompt err=%v, want ErrInvalidStreamInput", err)
	}
	if _, err := sess.SendTurn(ctx, "/model gemini-4-neon-high"); !errors.Is(err, ErrSlashCommandInStream) {
		t.Fatalf("slash prompt err=%v, want ErrSlashCommandInStream", err)
	}
	if _, err := sess.SendTurn(ctx, strings.Repeat("x", maxStreamLineBytes+1)); !errors.Is(err, ErrInvalidStreamInput) {
		t.Fatalf("oversized prompt err=%v, want ErrInvalidStreamInput", err)
	}

	if lines := readLines(t, filepath.Join(recDir, "stdin.log")); len(lines) != 0 {
		t.Fatalf("bad inputs must not write to stdin, wrote: %v", lines)
	}

	// Session must still be usable after rejected inputs, and whitespace is normalized.
	res, err := sess.SendRawLine(ctx, []byte(`{ "event" : "user" , "message" : { "content" : "valid prompt" } }`))
	if err != nil || res.Response != "reply-1" {
		t.Fatalf("session broken after bad inputs: res=%+v err=%v", res, err)
	}
	lines := readLines(t, filepath.Join(recDir, "stdin.log"))
	if len(lines) != 1 || lines[0] != `{"event":"user","message":{"content":"valid prompt"}}` {
		t.Fatalf("expected normalized stdin line, got %q", lines)
	}
}

func TestAgyStreamSlowSubscriberDoesNotBlock(t *testing.T) {
	installFakeAgyStream(t, "normal")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartAgyStream(ctx, AgyStreamConfig{})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}

	// Slow observer never reads from its tiny buffer.
	_, slowUnsub := sess.Subscribe(1)
	defer slowUnsub()

	// Healthy observer reads every event.
	fastCh, fastUnsub := sess.Subscribe(64)
	defer fastUnsub()

	var fastCount int
	var gotTool, gotSubagent bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range fastCh {
			fastCount++
			if ev.StepUpdate != nil {
				if ev.StepUpdate.ToolInfo != nil && ev.StepUpdate.ToolInfo.Name == "run_command" {
					gotTool = true
				}
				if ev.StepUpdate.SubagentInfo != nil && len(ev.StepUpdate.SubagentInfo.Subagents) == 1 {
					gotSubagent = true
				}
			}
		}
	}()

	for i := 0; i < 3; i++ {
		if _, err := sess.SendTurn(ctx, fmt.Sprintf("turn %d", i+1)); err != nil {
			t.Fatalf("turn %d failed: %v", i+1, err)
		}
	}
	if err := sess.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	<-done

	if sess.DroppedEvents() == 0 {
		t.Fatal("expected slow subscriber to cause DroppedEvents > 0")
	}
	if fastCount != 10 || !gotTool || !gotSubagent {
		t.Fatalf("healthy subscriber missed events: count=%d tool=%v subagent=%v", fastCount, gotTool, gotSubagent)
	}
}

func TestAgyStreamErrorAndProtocolFailures(t *testing.T) {
	t.Run("error_status", func(t *testing.T) {
		installFakeAgyStream(t, "error_status")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := StartAgyStream(ctx, AgyStreamConfig{})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(ctx)

		_, err = sess.SendTurn(ctx, "hi")
		var statusErr *inference.AgyStatusError
		if !errors.As(err, &statusErr) || statusErr.Status != "ERROR" {
			t.Fatalf("err=%v, want *inference.AgyStatusError(ERROR)", err)
		}
	})

	for _, mode := range []string{"bad_negative_tokens", "bad_total_tokens", "overflow_duration"} {
		t.Run(mode, func(t *testing.T) {
			installFakeAgyStream(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sess, err := StartAgyStream(ctx, AgyStreamConfig{})
			if err != nil {
				t.Fatalf("StartAgyStream: %v", err)
			}
			defer sess.Close(ctx)

			if _, err := sess.SendTurn(ctx, "hi"); !errors.Is(err, ErrStreamProtocol) {
				t.Fatalf("err=%v, want ErrStreamProtocol", err)
			}
			if _, err := sess.SendTurn(ctx, "after"); !errors.Is(err, ErrStreamClosed) {
				t.Fatalf("after protocol error err=%v, want ErrStreamClosed", err)
			}
		})
	}

	t.Run("decreasing_counters", func(t *testing.T) {
		installFakeAgyStream(t, "decreasing_counters")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := StartAgyStream(ctx, AgyStreamConfig{})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(ctx)

		if _, err := sess.SendTurn(ctx, "one"); err != nil {
			t.Fatalf("turn 1 failed: %v", err)
		}
		if _, err := sess.SendTurn(ctx, "two"); !errors.Is(err, ErrStreamProtocol) {
			t.Fatalf("turn 2 err=%v, want ErrStreamProtocol", err)
		}
		if _, err := sess.SendTurn(ctx, "three"); !errors.Is(err, ErrStreamClosed) {
			t.Fatalf("turn 3 after protocol error err=%v, want ErrStreamClosed", err)
		}
	})
}

func TestAgyStreamLargeLine(t *testing.T) {
	installFakeAgyStream(t, "large_line")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartAgyStream(ctx, AgyStreamConfig{})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(ctx)

	res, err := sess.SendTurn(ctx, "big output")
	if err != nil {
		t.Fatalf("SendTurn: %v", err)
	}
	if len(res.Response) != 150*1024 {
		t.Fatalf("response len=%d, want %d", len(res.Response), 150*1024)
	}
}

func TestAgyStreamTimeoutAndCrashAndIgnoreEOF(t *testing.T) {
	t.Run("timeout_poisons_session", func(t *testing.T) {
		installFakeAgyStream(t, "hang_mid_turn")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{GracefulCloseTimeout: 200 * time.Millisecond})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(context.Background())

		turnCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		if _, err := sess.SendTurn(turnCtx, "hang"); !errors.Is(err, inference.ErrTimeout) {
			t.Fatalf("err=%v, want inference.ErrTimeout", err)
		}
		if _, err := sess.SendTurn(context.Background(), "after"); !errors.Is(err, ErrStreamClosed) {
			t.Fatalf("after timeout err=%v, want ErrStreamClosed", err)
		}
	})

	t.Run("crash_includes_stderr", func(t *testing.T) {
		installFakeAgyStream(t, "crash_mid_turn")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := StartAgyStream(ctx, AgyStreamConfig{})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(ctx)

		_, err = sess.SendTurn(ctx, "boom")
		if err == nil || !strings.Contains(err.Error(), "fake crash stderr detail") {
			t.Fatalf("err=%v, want stderr detail", err)
		}
	})

	t.Run("close_kills_ignoring_eof", func(t *testing.T) {
		installFakeAgyStream(t, "ignore_eof")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{GracefulCloseTimeout: 150 * time.Millisecond})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		start := time.Now()
		_ = sess.Close(context.Background())
		if time.Since(start) > 3*time.Second {
			t.Fatalf("Close took too long to kill stuck child: %v", time.Since(start))
		}
	})
}

func TestAgyStreamRejectsInvalidConfig(t *testing.T) {
	_, err := StartAgyStream(context.Background(), AgyStreamConfig{Model: "   "})
	if !errors.Is(err, ErrInvalidStreamInput) {
		t.Fatalf("whitespace model err=%v, want ErrInvalidStreamInput", err)
	}
}

func TestAgyStreamBlockedStdinWriteRespectsContext(t *testing.T) {
	installFakeAgyStream(t, "never_read_stdin")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
		GracefulCloseTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(context.Background())

	turnCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = sess.SendTurn(turnCtx, strings.Repeat("p", 2*1024*1024))
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Fatalf("blocked stdin write ignored ctx deadline: took %v (err=%v)", elapsed, err)
	}
	if !errors.Is(err, inference.ErrTimeout) {
		t.Fatalf("err=%v, want inference.ErrTimeout", err)
	}
	// turnMu must be released and the session poisoned.
	if _, err := sess.SendTurn(context.Background(), "after"); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("after blocked write timeout err=%v, want ErrStreamClosed", err)
	}
}

type partialErrorWriter struct {
	mu    sync.Mutex
	calls int
}

func (w *partialErrorWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.calls++
	w.mu.Unlock()
	if len(p) > 5 {
		return 5, errors.New("partial write boom")
	}
	return 0, errors.New("write boom")
}

func (w *partialErrorWriter) Close() error { return nil }

func TestAgyStreamPartialStdinWritePoisonsSession(t *testing.T) {
	installFakeAgyStream(t, "normal")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
		GracefulCloseTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(context.Background())

	w := &partialErrorWriter{}
	sess.stdin = w

	if _, err := sess.SendTurn(context.Background(), "first"); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("first err=%v, want ErrStreamClosed", err)
	}
	if _, err := sess.SendTurn(context.Background(), "second"); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("second err=%v, want ErrStreamClosed", err)
	}
	w.mu.Lock()
	calls := w.calls
	w.mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected poisoned session to block second write, got %d writes", calls)
	}
}

func TestAgyStreamProtocolErrorKillsChild(t *testing.T) {
	for _, mode := range []string{"malformed_stdout", "oversized_stdout"} {
		t.Run(mode, func(t *testing.T) {
			installFakeAgyStream(t, mode)
			sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
				GracefulCloseTimeout: 5 * time.Second,
			})
			if err != nil {
				t.Fatalf("StartAgyStream: %v", err)
			}

			if _, err := sess.SendTurn(context.Background(), "go"); !errors.Is(err, ErrStreamProtocol) {
				t.Fatalf("err=%v, want ErrStreamProtocol", err)
			}
			start := time.Now()
			_ = sess.Close(context.Background())
			if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
				t.Fatalf("Close burned graceful timeout after protocol error: %v", elapsed)
			}
			if _, err := sess.SendTurn(context.Background(), "after"); !errors.Is(err, ErrStreamClosed) {
				t.Fatalf("after protocol error err=%v, want ErrStreamClosed", err)
			}
		})
	}
}

func TestAgyStreamErrorTurnKeepsBaselinesInSync(t *testing.T) {
	t.Run("error_with_usage", func(t *testing.T) {
		installFakeAgyStream(t, "error_then_success")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(context.Background())

		res1, err := sess.SendTurn(context.Background(), "one")
		var statusErr *inference.AgyStatusError
		if !errors.As(err, &statusErr) || statusErr.Status != "ERROR" {
			t.Fatalf("turn 1 err=%v, want *inference.AgyStatusError(ERROR)", err)
		}
		if res1.TurnUsage.InputTokens != 100 || res1.TurnDuration != time.Second || res1.TurnIndex != 1 || res1.NumTurns != 1 {
			t.Fatalf("turn 1 result desynced: %+v", res1)
		}
		if sess.ConversationID() != "conv-warm-1" {
			t.Fatalf("ConversationID=%q after error turn, want conv-warm-1", sess.ConversationID())
		}

		res2, err := sess.SendTurn(context.Background(), "two")
		if err != nil {
			t.Fatalf("turn 2 failed: %v", err)
		}
		if res2.TurnUsage.InputTokens != 50 || res2.TurnUsage.OutputTokens != 10 {
			t.Fatalf("turn 2 TurnUsage=%+v, want in=50 out=10", res2.TurnUsage)
		}
		if res2.TurnDuration != 500*time.Millisecond {
			t.Fatalf("turn 2 TurnDuration=%v, want 500ms", res2.TurnDuration)
		}
		if res2.TurnIndex != 2 || res2.NumTurns != 2 {
			t.Fatalf("turn 2 TurnIndex=%d NumTurns=%d, want 2/2", res2.TurnIndex, res2.NumTurns)
		}
		if res2.CumulativeUsage.InputTokens != 150 {
			t.Fatalf("turn 2 CumulativeUsage=%+v, want in=150", res2.CumulativeUsage)
		}
	})

	t.Run("error_nil_usage", func(t *testing.T) {
		installFakeAgyStream(t, "error_nil_usage_then_success")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(context.Background())

		_, err = sess.SendTurn(context.Background(), "one")
		var statusErr *inference.AgyStatusError
		if !errors.As(err, &statusErr) || statusErr.Status != "ERROR" {
			t.Fatalf("turn 1 err=%v, want *inference.AgyStatusError(ERROR)", err)
		}
		res2, err := sess.SendTurn(context.Background(), "two")
		if err != nil {
			t.Fatalf("turn 2 failed: %v", err)
		}
		if res2.TurnUsage.InputTokens != 40 || res2.TurnIndex != 2 || res2.NumTurns != 1 {
			t.Fatalf("turn 2 unexpected result: %+v", res2)
		}
	})

	t.Run("error_nil_usage_decreasing_dur_and_turns", func(t *testing.T) {
		installFakeAgyStream(t, "error_nil_usage_decreasing_dur_turns")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(context.Background())

		_, err = sess.SendTurn(context.Background(), "one")
		var statusErr *inference.AgyStatusError
		if !errors.As(err, &statusErr) || statusErr.Status != "ERROR" {
			t.Fatalf("turn 1 err=%v, want *inference.AgyStatusError(ERROR)", err)
		}
		if _, err := sess.SendTurn(context.Background(), "two"); !errors.Is(err, ErrStreamProtocol) {
			t.Fatalf("turn 2 err=%v, want ErrStreamProtocol", err)
		}
		if _, err := sess.SendTurn(context.Background(), "three"); !errors.Is(err, ErrStreamClosed) {
			t.Fatalf("turn 3 after protocol error err=%v, want ErrStreamClosed", err)
		}
	})
}

func TestAgyStreamSubscribeReplaysInitExactlyOnce(t *testing.T) {
	installFakeAgyStream(t, "normal")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}

	// Wait until init has definitely arrived before subscribing.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && sess.InitCount() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if sess.InitCount() != 1 {
		t.Fatalf("init did not arrive in time: InitCount=%d", sess.InitCount())
	}

	evCh, unsub := sess.Subscribe(64)
	defer unsub()

	var events []StreamEvent
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range evCh {
			events = append(events, ev)
		}
	}()

	if _, err := sess.SendTurn(context.Background(), "hi"); err != nil {
		t.Fatalf("SendTurn: %v", err)
	}
	if err := sess.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	<-done

	if len(events) != 4 {
		t.Fatalf("got %d events, want 4 (1 replayed init + 2 step_update + 1 result)", len(events))
	}
	if events[0].Event != StreamEventInit {
		t.Fatalf("first event=%q, want %q", events[0].Event, StreamEventInit)
	}
	initCount := 0
	for _, ev := range events {
		if ev.Event == StreamEventInit {
			initCount++
		}
	}
	if initCount != 1 {
		t.Fatalf("got %d init events, want 1", initCount)
	}

	// Subscribing after close also replays the cached init once then closes.
	lateCh, lateUnsub := sess.Subscribe(4)
	defer lateUnsub()
	var late []StreamEvent
	for ev := range lateCh {
		late = append(late, ev)
	}
	if len(late) != 1 || late[0].Event != StreamEventInit {
		t.Fatalf("late subscriber got %+v, want 1 init event", late)
	}
}

func TestAgyStreamRejectsDuplicateAndMismatchedInit(t *testing.T) {
	t.Run("duplicate_init", func(t *testing.T) {
		installFakeAgyStream(t, "duplicate_init")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
			GracefulCloseTimeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}

		turnCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := sess.SendTurn(turnCtx, "go"); !errors.Is(err, ErrStreamProtocol) {
			t.Fatalf("err=%v, want ErrStreamProtocol", err)
		}
		start := time.Now()
		_ = sess.Close(context.Background())
		if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
			t.Fatalf("Close burned graceful timeout after duplicate init: %v", elapsed)
		}
	})

	t.Run("init_mismatch_conv", func(t *testing.T) {
		installFakeAgyStream(t, "init_mismatch_conv")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
			ConversationID:       "conv-expected",
			GracefulCloseTimeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}
		defer sess.Close(context.Background())

		select {
		case <-sess.readerDoneCh:
		case <-time.After(2 * time.Second):
			t.Fatal("reader did not fail on mismatched init conversation_id")
		}
		if _, err := sess.SendTurn(context.Background(), "go"); !errors.Is(err, ErrStreamProtocol) {
			t.Fatalf("err=%v, want ErrStreamProtocol", err)
		}
	})
}

func TestAgyStreamStderrRetainsTail(t *testing.T) {
	installFakeAgyStream(t, "chatty_stderr_crash")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(context.Background())

	_, err = sess.SendTurn(context.Background(), "boom")
	if err == nil || !strings.Contains(err.Error(), "FINAL_BOOM_SENTINEL") {
		t.Fatalf("err=%v, want FINAL_BOOM_SENTINEL from stderr tail", err)
	}
	if len(err.Error()) > 8*1024 {
		t.Fatalf("error embedded too much stderr: %d bytes", len(err.Error()))
	}
	if got := sess.Stderr(); !strings.Contains(got, "FINAL_BOOM_SENTINEL") || len(got) > maxStderrBufferBytes {
		t.Fatalf("Stderr() len=%d missing tail sentinel", len(got))
	}
}

func TestAgyStreamInitError(t *testing.T) {
	installFakeAgyStream(t, "init_error")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(context.Background())

	_, err = sess.SendTurn(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "fake startup boom") {
		t.Fatalf("err=%v, want fake startup boom", err)
	}
}

func TestAgyStreamConcurrentCloseAndSendTurn(t *testing.T) {
	installFakeAgyStream(t, "hang_mid_turn")
	for i := 0; i < 10; i++ {
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
			GracefulCloseTimeout: 50 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("iter %d StartAgyStream: %v", i, err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, _ = sess.SendTurn(ctx, "hello")
		}()
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(i*3) * time.Millisecond)
			_ = sess.Close(context.Background())
		}()
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("iter %d concurrent Close+SendTurn hung", i)
		}
	}
}

func TestAgyStreamQueuedTurnCancelDoesNotWaitOrAbortActive(t *testing.T) {
	recDir := installFakeAgyStream(t, "hang_mid_turn")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
		GracefulCloseTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(context.Background())

	activeDone := make(chan error, 1)
	activeCtx, activeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer activeCancel()
	go func() {
		_, err := sess.SendTurn(activeCtx, "active")
		activeDone <- err
	}()

	// Wait until the helper records the active turn so turnSem ownership is established.
	stdinLog := filepath.Join(recDir, "stdin.log")
	ready := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range readLines(t, stdinLog) {
			if strings.Contains(line, `"active"`) {
				ready = true
				break
			}
		}
		if ready {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !ready {
		t.Fatal("timed out waiting for active turn to reach helper stdin.log")
	}

	queuedCtx, queuedCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer queuedCancel()
	start := time.Now()
	_, err = sess.SendTurn(queuedCtx, "queued")
	elapsed := time.Since(start)

	if elapsed > 600*time.Millisecond {
		t.Fatalf("queued canceled turn blocked on active turn: took %v (err=%v)", elapsed, err)
	}
	if !errors.Is(err, inference.ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued err=%v, want inference.ErrTimeout and context.DeadlineExceeded", err)
	}
	// Canceling the queued turn must not have aborted the active turn.
	select {
	case aErr := <-activeDone:
		t.Fatalf("active turn aborted by queued cancel: %v", aErr)
	default:
	}
	activeCancel()
	<-activeDone
}

func TestAgyStreamSubscribersGetIsolatedResultCopies(t *testing.T) {
	installFakeAgyStream(t, "normal")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(context.Background())

	ch1, unsub1 := sess.Subscribe(16)
	defer unsub1()
	ch2, unsub2 := sess.Subscribe(16)
	defer unsub2()

	res, err := sess.SendTurn(context.Background(), "hello")
	if err != nil {
		t.Fatalf("SendTurn: %v", err)
	}

	readResult := func(ch <-chan StreamEvent) *AgyResultPayload {
		for {
			select {
			case ev := <-ch:
				if ev.Event == StreamEventResult {
					return ev.Result
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for result event")
			}
		}
	}
	r1 := readResult(ch1)
	r2 := readResult(ch2)
	if r1 == r2 || r1 == res.RawResult || r2 == res.RawResult {
		t.Fatalf("subscribers and TurnResult share *AgyResultPayload pointer")
	}
	r1.Response = "mutated"
	r1.Usage.InputTokens = 999999
	if r2.Response == "mutated" || r2.Usage.InputTokens == 999999 {
		t.Fatalf("mutation in subscriber 1 leaked to subscriber 2: %+v", r2)
	}
	if res.RawResult.Response == "mutated" || res.RawResult.Usage.InputTokens == 999999 {
		t.Fatalf("mutation in subscriber 1 leaked to TurnResult.RawResult: %+v", res.RawResult)
	}
}

func TestAgyStreamCloseHonorsCallerContextIndependently(t *testing.T) {
	installFakeAgyStream(t, "ignore_eof")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
		GracefulCloseTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}

	longDone := make(chan error, 1)
	go func() {
		longDone <- sess.Close(context.Background())
	}()
	time.Sleep(50 * time.Millisecond)

	shortCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = sess.Close(shortCtx)
	elapsed := time.Since(start)
	if elapsed > 800*time.Millisecond {
		t.Fatalf("second Close ignored its own short ctx: took %v (err=%v)", elapsed, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second Close err=%v, want context.DeadlineExceeded", err)
	}
	sess.abortProcess()
	<-longDone
}

func TestAgyStreamUnsolicitedResult(t *testing.T) {
	t.Run("aborts_on_unsolicited_result", func(t *testing.T) {
		installFakeAgyStream(t, "unsolicited_result")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
			GracefulCloseTimeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}

		select {
		case <-sess.readerDoneCh:
		case <-time.After(2 * time.Second):
			_ = sess.Close(context.Background())
			t.Fatal("reader did not abort on unsolicited result event")
		}

		if _, err := sess.SendTurn(context.Background(), "after"); !errors.Is(err, ErrStreamClosed) || !errors.Is(err, ErrStreamProtocol) {
			t.Fatalf("SendTurn after unsolicited result err=%v, want ErrStreamClosed wrapping ErrStreamProtocol", err)
		}
		start := time.Now()
		_ = sess.Close(context.Background())
		if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
			t.Fatalf("Close burned graceful timeout after unsolicited result: %v", elapsed)
		}
	})

	t.Run("allows_stray_result_during_close", func(t *testing.T) {
		installFakeAgyStream(t, "stray_result_on_eof")
		sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
			GracefulCloseTimeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("StartAgyStream: %v", err)
		}

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && sess.InitCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		if sess.InitCount() != 1 {
			_ = sess.Close(context.Background())
			t.Fatalf("init did not arrive in time: InitCount=%d", sess.InitCount())
		}

		if err := sess.Close(context.Background()); err != nil {
			t.Fatalf("Close with stray result on EOF failed: %v", err)
		}
		if sess.hasReaderError() {
			t.Fatalf("stray result during Close set unexpected readerErr: %v", sess.readerErr)
		}
	})
}

func TestAgyStreamCloseWithCanceledContextMarksClosedImmediately(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	for i := 0; i < 200; i++ {
		waitDone := make(chan struct{})
		close(waitDone)
		w := &partialErrorWriter{}
		sess := &AgyStreamSession{
			cfg:        AgyStreamConfig{GracefulCloseTimeout: 50 * time.Millisecond},
			stdin:      w,
			procCancel: func() {},
			turnSem:    make(chan struct{}, 1),
			waitDone:   waitDone,
			closeDone:  make(chan struct{}),
		}
		err := sess.Close(canceledCtx)
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("iter %d Close(canceledCtx) err=%v, want nil or context.Canceled", i, err)
		}
		if _, sendErr := sess.SendTurn(context.Background(), "after-close"); !errors.Is(sendErr, ErrStreamClosed) {
			t.Fatalf("iter %d SendTurn immediately after Close(canceledCtx) err=%v, want ErrStreamClosed", i, sendErr)
		}
		<-sess.closeDone
		w.mu.Lock()
		calls := w.calls
		w.mu.Unlock()
		if calls != 0 {
			t.Fatalf("iter %d SendTurn after Close(canceledCtx) wrote %d times", i, calls)
		}
	}
}

func TestAgyStreamUnexpectedStdoutEOFAbortsProcess(t *testing.T) {
	installFakeAgyStream(t, "stdout_eof_stays_alive")
	sess, err := StartAgyStream(context.Background(), AgyStreamConfig{
		GracefulCloseTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartAgyStream: %v", err)
	}
	defer sess.Close(context.Background())

	if _, err := sess.SendTurn(context.Background(), "close-stdout"); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("err=%v, want ErrStreamClosed", err)
	}
	select {
	case <-sess.waitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("child process stayed alive after unexpected stdout EOF")
	}
}
