package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/jbrinkman/kairon/internal/kaironbin/kaironbintest"
)

// TestHelperProcess runs a cross-platform fake `agy acp` server over stdin/stdout
// using the real ACP SDK. It is skipped unless GO_WANT_ACP_HELPER=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ACP_HELPER") != "1" {
		return
	}

	args := helperArgsAfterSeparator(os.Args)
	recDir := os.Getenv("ACP_HELPER_REC_DIR")
	if recDir != "" {
		_ = os.WriteFile(filepath.Join(recDir, "argv"), []byte(strings.Join(args, "\n")+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(recDir, "env"), []byte(strings.Join(os.Environ(), "\n")+"\n"), 0o600)
	}

	agent := &fakeACPAgent{recDir: recDir}
	conn := sdk.NewAgentSideConnection(agent, os.Stdout, os.Stdin)
	conn.SetLogger(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	agent.conn = conn

	<-conn.Done()
	os.Exit(0)
}

func helperArgsAfterSeparator(argv []string) []string {
	for i, a := range argv {
		if a == "--" {
			return argv[i+1:]
		}
	}
	return nil
}

type recordedInit struct {
	ProtocolVersion sdk.ProtocolVersion `json:"protocolVersion"`
	ReadTextFile    bool                `json:"readTextFile"`
	WriteTextFile   bool                `json:"writeTextFile"`
}

type fakeACPAgent struct {
	conn   *sdk.AgentSideConnection
	recDir string
}

func (a *fakeACPAgent) Authenticate(context.Context, sdk.AuthenticateRequest) (sdk.AuthenticateResponse, error) {
	return sdk.AuthenticateResponse{}, nil
}

func (a *fakeACPAgent) Initialize(_ context.Context, params sdk.InitializeRequest) (sdk.InitializeResponse, error) {
	if a.recDir != "" {
		rec := recordedInit{
			ProtocolVersion: params.ProtocolVersion,
			ReadTextFile:    params.ClientCapabilities.Fs.ReadTextFile,
			WriteTextFile:   params.ClientCapabilities.Fs.WriteTextFile,
		}
		if b, err := json.Marshal(rec); err == nil {
			_ = os.WriteFile(filepath.Join(a.recDir, "init.json"), b, 0o600)
		}
	}
	return sdk.InitializeResponse{
		ProtocolVersion: sdk.ProtocolVersionNumber,
		AgentInfo: &sdk.Implementation{
			Name:    "fake-agy-acp",
			Version: "0.1.0",
		},
	}, nil
}

func (a *fakeACPAgent) Logout(context.Context, sdk.LogoutRequest) (sdk.LogoutResponse, error) {
	return sdk.LogoutResponse{}, nil
}

func (a *fakeACPAgent) Cancel(context.Context, sdk.CancelNotification) error {
	return nil
}

func (a *fakeACPAgent) CloseSession(context.Context, sdk.CloseSessionRequest) (sdk.CloseSessionResponse, error) {
	return sdk.CloseSessionResponse{}, nil
}

func (a *fakeACPAgent) ListSessions(context.Context, sdk.ListSessionsRequest) (sdk.ListSessionsResponse, error) {
	return sdk.ListSessionsResponse{}, nil
}

func (a *fakeACPAgent) NewSession(context.Context, sdk.NewSessionRequest) (sdk.NewSessionResponse, error) {
	return sdk.NewSessionResponse{SessionId: "agy-sess-1"}, nil
}

func (a *fakeACPAgent) ResumeSession(context.Context, sdk.ResumeSessionRequest) (sdk.ResumeSessionResponse, error) {
	return sdk.ResumeSessionResponse{}, nil
}

func (a *fakeACPAgent) SetSessionConfigOption(context.Context, sdk.SetSessionConfigOptionRequest) (sdk.SetSessionConfigOptionResponse, error) {
	return sdk.SetSessionConfigOptionResponse{}, nil
}

func (a *fakeACPAgent) SetSessionMode(context.Context, sdk.SetSessionModeRequest) (sdk.SetSessionModeResponse, error) {
	return sdk.SetSessionModeResponse{}, nil
}

func (a *fakeACPAgent) Prompt(ctx context.Context, params sdk.PromptRequest) (sdk.PromptResponse, error) {
	var text string
	for _, blk := range params.Prompt {
		if blk.Text != nil {
			text += blk.Text.Text
		}
	}

	switch {
	case strings.HasPrefix(text, "read:"):
		target := strings.TrimPrefix(text, "read:")
		resp, err := a.conn.ReadTextFile(ctx, sdk.ReadTextFileRequest{
			SessionId: params.SessionId,
			Path:      target,
		})
		if err != nil {
			_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
				SessionId: params.SessionId,
				Update:    sdk.UpdateAgentMessageText("ERR:" + err.Error()),
			})
			return sdk.PromptResponse{StopReason: sdk.StopReasonEndTurn}, nil
		}
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdateAgentMessageText("OK:" + resp.Content),
		})
		return sdk.PromptResponse{StopReason: sdk.StopReasonEndTurn}, nil

	case strings.HasPrefix(text, "write:"):
		rest := strings.TrimPrefix(text, "write:")
		target, body, _ := strings.Cut(rest, "|")
		_, err := a.conn.WriteTextFile(ctx, sdk.WriteTextFileRequest{
			SessionId: params.SessionId,
			Path:      target,
			Content:   body,
		})
		if err != nil {
			_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
				SessionId: params.SessionId,
				Update:    sdk.UpdateAgentMessageText("ERR:" + err.Error()),
			})
			return sdk.PromptResponse{StopReason: sdk.StopReasonEndTurn}, nil
		}
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdateAgentMessageText("OK:written"),
		})
		return sdk.PromptResponse{StopReason: sdk.StopReasonEndTurn}, nil

	case text == "perm":
		resp, err := a.conn.RequestPermission(ctx, sdk.RequestPermissionRequest{
			SessionId: params.SessionId,
			ToolCall: sdk.ToolCallUpdate{
				ToolCallId: "tc-1",
				Title:      strPtr("Run shell command"),
			},
			Options: []sdk.PermissionOption{
				{OptionId: "allow-once", Name: "Allow once", Kind: sdk.PermissionOptionKindAllowOnce},
				{OptionId: "reject-once", Name: "Reject once", Kind: sdk.PermissionOptionKindRejectOnce},
			},
		})
		if err != nil {
			_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
				SessionId: params.SessionId,
				Update:    sdk.UpdateAgentMessageText("ERR:" + err.Error()),
			})
			return sdk.PromptResponse{StopReason: sdk.StopReasonEndTurn}, nil
		}
		outcome := "cancelled"
		if resp.Outcome.Selected != nil {
			outcome = "selected:" + string(resp.Outcome.Selected.OptionId)
		}
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdateAgentMessageText("PERM:" + outcome),
		})
		return sdk.PromptResponse{StopReason: sdk.StopReasonEndTurn}, nil

	default:
		// Emit non-text updates plus multiple text chunks to exercise ACP framing.
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdateAgentThoughtText("thinking..."),
		})
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.StartToolCall("tc-stream", "inspect workspace"),
		})
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdateToolCall("tc-stream", sdk.WithUpdateStatus(sdk.ToolCallStatusCompleted)),
		})
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdatePlan(sdk.PlanEntry{Content: "answer user", Priority: sdk.PlanEntryPriorityMedium, Status: sdk.PlanEntryStatusInProgress}),
		})
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdateAgentMessageText("hello "),
		})
		_ = a.conn.SessionUpdate(ctx, sdk.SessionNotification{
			SessionId: params.SessionId,
			Update:    sdk.UpdateAgentMessageText("from agy: " + text),
		})
		return sdk.PromptResponse{StopReason: sdk.StopReasonEndTurn}, nil
	}
}

func strPtr(s string) *string { return &s }

func installFakeACPServer(t *testing.T) string {
	t.Helper()
	recDir := t.TempDir()
	orig := newACPCommand
	newACPCommand = func(ctx context.Context, binary string, args []string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=TestHelperProcess", "--", binary}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = append(os.Environ(),
			"GO_WANT_ACP_HELPER=1",
			"ACP_HELPER_REC_DIR="+recDir,
		)
		return cmd
	}
	t.Cleanup(func() { newACPCommand = orig })
	return recDir
}

func collectStream(t *testing.T, ch <-chan *StreamingResponse) []*StreamingResponse {
	t.Helper()
	var got []*StreamingResponse
	timeout := time.After(5 * time.Second)
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return got
			}
			got = append(got, msg)
		case <-timeout:
			t.Fatalf("timed out waiting for stream completion; received %d messages", len(got))
		}
	}
}

func joinedText(msgs []*StreamingResponse) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.Type == "text" {
			b.WriteString(m.Content)
		}
	}
	return b.String()
}

func createSymlinkOrSkip(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable on Windows without developer privileges: %v", err)
		}
		t.Fatalf("os.Symlink(%q, %q): %v", oldname, newname, err)
	}
}

func TestDefaultConfigAndCommandUseAgyACP(t *testing.T) {
	t.Chdir(t.TempDir())

	c := NewClient(nil)
	cmd := c.command(context.Background())

	if filepath.Base(cmd.Path) != "agy" && cmd.Args[0] != "agy" {
		t.Fatalf("command binary = %q (args=%v), want agy", cmd.Path, cmd.Args)
	}
	wantArgs := []string{"agy", "acp"}
	if !slices.Equal(cmd.Args, wantArgs) {
		t.Fatalf("cmd.Args = %v, want %v", cmd.Args, wantArgs)
	}
	kaironbintest.AssertEnv(t, cmd.Env)
}

func TestCommandBinaryAgentAndEnvOverrides(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	cfg := DefaultConnectionConfig()
	cfg.BinaryPath = "/custom/bin/agy"
	cfg.Agent = "backend-lead"
	cfg.Cwd = tmp
	cfg.Env = []string{
		"AGY_TEST_VAR=alpha",
		"PATH=/custom/tools",
	}

	c := NewClient(cfg)
	cmd := c.command(context.Background())

	wantArgs := []string{"/custom/bin/agy", "acp", "--agent", "backend-lead"}
	if !slices.Equal(cmd.Args, wantArgs) {
		t.Fatalf("cmd.Args = %v, want %v", cmd.Args, wantArgs)
	}
	if cmd.Dir != tmp {
		t.Fatalf("cmd.Dir = %q, want %q", cmd.Dir, tmp)
	}
	kaironbintest.AssertEnv(t, cmd.Env)

	foundCustom := false
	foundCustomPath := false
	for _, kv := range cmd.Env {
		if kv == "AGY_TEST_VAR=alpha" {
			foundCustom = true
		}
		if strings.HasPrefix(kv, "PATH=") && strings.Contains(kv, "/custom/tools") {
			foundCustomPath = true
		}
	}
	if !foundCustom {
		t.Fatalf("expected AGY_TEST_VAR=alpha in cmd.Env")
	}
	if !foundCustomPath {
		t.Fatalf("expected custom PATH entry preserved after kaironbin dir")
	}
}

func TestValidateConnectionConfig(t *testing.T) {
	validCwd := t.TempDir()

	valid := DefaultConnectionConfig()
	valid.Cwd = validCwd
	if err := ValidateConnectionConfig(valid); err != nil {
		t.Fatalf("valid default config rejected: %v", err)
	}

	validEmptyBinary := DefaultConnectionConfig()
	validEmptyBinary.BinaryPath = ""
	validEmptyBinary.Cwd = validCwd
	if err := ValidateConnectionConfig(validEmptyBinary); err != nil {
		t.Fatalf("empty binary path (defaults to agy) rejected: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(*ConnectionConfig)
		wantErr error
	}{
		{
			name:    "kiro_cli_bare",
			mutate:  func(c *ConnectionConfig) { c.BinaryPath = "kiro-cli" },
			wantErr: ErrInvalidBinary,
		},
		{
			name:    "kiro_cli_unix_path",
			mutate:  func(c *ConnectionConfig) { c.BinaryPath = "/usr/local/bin/kiro-cli" },
			wantErr: ErrInvalidBinary,
		},
		{
			name:    "kiro_cli_windows_path",
			mutate:  func(c *ConnectionConfig) { c.BinaryPath = `C:\Tools\KIRO-CLI.EXE` },
			wantErr: ErrInvalidBinary,
		},
		{
			name:    "whitespace_binary",
			mutate:  func(c *ConnectionConfig) { c.BinaryPath = "   " },
			wantErr: ErrInvalidBinary,
		},
		{
			name:    "whitespace_agent",
			mutate:  func(c *ConnectionConfig) { c.Agent = "  " },
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "malformed_env_no_equals",
			mutate:  func(c *ConnectionConfig) { c.Env = []string{"NO_VALUE"} },
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "malformed_env_empty_key",
			mutate:  func(c *ConnectionConfig) { c.Env = []string{"=val"} },
			wantErr: ErrInvalidConfig,
		},
		{
			name:   "relative_cwd",
			mutate: func(c *ConnectionConfig) { c.Cwd = "relative/dir" },
		},
		{
			name:   "zero_timeout",
			mutate: func(c *ConnectionConfig) { c.RequestTimeout = 0 },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConnectionConfig()
			cfg.Cwd = validCwd
			tc.mutate(cfg)
			err := ValidateConnectionConfig(cfg)
			if err == nil {
				t.Fatalf("expected validation error, got nil")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want errors.Is(_, %v)", err, tc.wantErr)
			}
		})
	}
}

func TestRequestPermissionDeniesByDefault(t *testing.T) {
	c := NewClient(nil)

	t.Run("selects_reject_once_when_available", func(t *testing.T) {
		resp, err := c.client.RequestPermission(context.Background(), sdk.RequestPermissionRequest{
			SessionId: "sess-1",
			Options: []sdk.PermissionOption{
				{OptionId: "allow-1", Name: "Allow once", Kind: sdk.PermissionOptionKindAllowOnce},
				{OptionId: "reject-always", Name: "Reject always", Kind: sdk.PermissionOptionKindRejectAlways},
				{OptionId: "reject-1", Name: "Reject once", Kind: sdk.PermissionOptionKindRejectOnce},
			},
		})
		if err != nil {
			t.Fatalf("RequestPermission error: %v", err)
		}
		if resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "reject-1" {
			t.Fatalf("outcome = %+v, want selected reject-1", resp.Outcome)
		}
	})

	t.Run("selects_reject_always_when_no_reject_once", func(t *testing.T) {
		resp, err := c.client.RequestPermission(context.Background(), sdk.RequestPermissionRequest{
			SessionId: "sess-1",
			Options: []sdk.PermissionOption{
				{OptionId: "allow-1", Name: "Allow once", Kind: sdk.PermissionOptionKindAllowOnce},
				{OptionId: "reject-always", Name: "Reject always", Kind: sdk.PermissionOptionKindRejectAlways},
			},
		})
		if err != nil {
			t.Fatalf("RequestPermission error: %v", err)
		}
		if resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "reject-always" {
			t.Fatalf("outcome = %+v, want selected reject-always", resp.Outcome)
		}
	})

	t.Run("cancels_when_only_allow_options_exist", func(t *testing.T) {
		resp, err := c.client.RequestPermission(context.Background(), sdk.RequestPermissionRequest{
			SessionId: "sess-1",
			Options: []sdk.PermissionOption{
				{OptionId: "allow-1", Name: "Allow once", Kind: sdk.PermissionOptionKindAllowOnce},
			},
		})
		if err != nil {
			t.Fatalf("RequestPermission error: %v", err)
		}
		if resp.Outcome.Cancelled == nil {
			t.Fatalf("outcome = %+v, want cancelled when no reject option is offered", resp.Outcome)
		}
	})

	t.Run("cancels_when_options_empty", func(t *testing.T) {
		resp, err := c.client.RequestPermission(context.Background(), sdk.RequestPermissionRequest{
			SessionId: "sess-1",
		})
		if err != nil {
			t.Fatalf("RequestPermission error: %v", err)
		}
		if resp.Outcome.Cancelled == nil {
			t.Fatalf("outcome = %+v, want cancelled when no options are offered", resp.Outcome)
		}
	})
}

func TestRequestPermissionUsesInjectedHandler(t *testing.T) {
	var seen sdk.RequestPermissionRequest
	cfg := DefaultConnectionConfig()
	cfg.PermissionHandler = PermissionHandlerFunc(func(_ context.Context, req sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
		seen = req
		return sdk.RequestPermissionResponse{
			Outcome: sdk.NewRequestPermissionOutcomeSelected("allow-1"),
		}, nil
	})
	c := NewClient(cfg)

	req := sdk.RequestPermissionRequest{
		SessionId: "sess-42",
		ToolCall:  sdk.ToolCallUpdate{ToolCallId: "call-7"},
		Options: []sdk.PermissionOption{
			{OptionId: "allow-1", Name: "Allow once", Kind: sdk.PermissionOptionKindAllowOnce},
			{OptionId: "reject-1", Name: "Reject once", Kind: sdk.PermissionOptionKindRejectOnce},
		},
	}
	resp, err := c.client.RequestPermission(context.Background(), req)
	if err != nil {
		t.Fatalf("RequestPermission error: %v", err)
	}
	if seen.SessionId != "sess-42" || seen.ToolCall.ToolCallId != "call-7" {
		t.Fatalf("handler received %+v, want session sess-42 and call-7", seen)
	}
	if resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "allow-1" {
		t.Fatalf("outcome = %+v, want selected allow-1", resp.Outcome)
	}

	t.Run("rejects_invalid_empty_outcome_from_handler", func(t *testing.T) {
		badCfg := DefaultConnectionConfig()
		badCfg.PermissionHandler = PermissionHandlerFunc(func(context.Context, sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
			return sdk.RequestPermissionResponse{}, nil
		})
		badClient := NewClient(badCfg)
		if _, err := badClient.client.RequestPermission(context.Background(), req); err == nil {
			t.Fatal("expected error for zero-value RequestPermissionResponse")
		}
	})
}

func TestFileOperationsFailClosedWithoutAuthorizer(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(existing, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	c := NewClient(DefaultConnectionConfig())

	if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: existing}); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("ReadTextFile err = %v, want ErrPathDenied", err)
	}

	target := filepath.Join(dir, "created.txt")
	if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{Path: target, Content: "nope"}); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("WriteTextFile err = %v, want ErrPathDenied", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied WriteTextFile should not create %s", target)
	}
}

func TestFileOperationsWithRootPathAuthorizer(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(allowed, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	allowedFile := filepath.Join(allowed, "sub", "hello.txt")
	if err := os.WriteFile(allowedFile, []byte("line1\nline2\nline3\nline4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	auth, err := NewRootPathAuthorizer(allowed)
	if err != nil {
		t.Fatalf("NewRootPathAuthorizer: %v", err)
	}
	cfg := DefaultConnectionConfig()
	cfg.Cwd = allowed
	cfg.PathAuthorizer = auth
	c := NewClient(cfg)

	t.Run("read_full_and_sliced_lines", func(t *testing.T) {
		resp, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: allowedFile})
		if err != nil {
			t.Fatalf("ReadTextFile: %v", err)
		}
		if resp.Content != "line1\nline2\nline3\nline4\n" {
			t.Fatalf("content = %q, want full file", resp.Content)
		}

		line, limit := 2, 2
		sliced, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
			Path:  allowedFile,
			Line:  &line,
			Limit: &limit,
		})
		if err != nil {
			t.Fatalf("ReadTextFile sliced: %v", err)
		}
		if sliced.Content != "line2\nline3\n" {
			t.Fatalf("sliced content = %q, want %q", sliced.Content, "line2\nline3\n")
		}

		zero := 0
		empty, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{
			Path:  allowedFile,
			Limit: &zero,
		})
		if err != nil || empty.Content != "" {
			t.Fatalf("limit=0 got (%q, %v), want (\"\", nil)", empty.Content, err)
		}

		badLine := 0
		if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: allowedFile, Line: &badLine}); err == nil {
			t.Fatal("expected error for line=0")
		}
	})

	t.Run("write_inside_allowed_creates_parents", func(t *testing.T) {
		newFile := filepath.Join(allowed, "nested", "dir", "out.txt")
		if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{
			Path:    newFile,
			Content: "written safely",
		}); err != nil {
			t.Fatalf("WriteTextFile: %v", err)
		}
		got, err := os.ReadFile(newFile)
		if err != nil {
			t.Fatalf("os.ReadFile: %v", err)
		}
		if string(got) != "written safely" {
			t.Fatalf("got %q, want %q", string(got), "written safely")
		}
	})

	t.Run("blocks_relative_and_dotdot_escapes", func(t *testing.T) {
		sep := string(filepath.Separator)
		badPaths := []string{
			"../outside/secret.txt",
			"relative.txt",
			allowed + sep + ".." + sep + "outside" + sep + "secret.txt",
			allowed + sep + "sub" + sep + ".." + sep + ".." + sep + "outside" + sep + "secret.txt",
			filepath.Join(allowed, "..", "outside", "secret.txt"),
			outsideFile,
			allowedFile + "\x00.txt",
		}
		for _, p := range badPaths {
			if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: p}); !errors.Is(err, ErrPathDenied) {
				t.Errorf("ReadTextFile(%q) err = %v, want ErrPathDenied", p, err)
			}
			if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{Path: p, Content: "evil"}); !errors.Is(err, ErrPathDenied) {
				t.Errorf("WriteTextFile(%q) err = %v, want ErrPathDenied", p, err)
			}
		}
		got, err := os.ReadFile(outsideFile)
		if err != nil || string(got) != "top-secret" {
			t.Fatalf("outsideFile was modified: %q (%v)", string(got), err)
		}
	})

	t.Run("blocks_symlink_escapes_and_dangling_symlinks", func(t *testing.T) {
		// Symlink inside root -> existing file outside root.
		fileEscape := filepath.Join(allowed, "link-secret.txt")
		createSymlinkOrSkip(t, outsideFile, fileEscape)
		if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: fileEscape}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("ReadTextFile(symlink escape) err = %v, want ErrPathDenied", err)
		}
		if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{Path: fileEscape, Content: "pwn"}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("WriteTextFile(symlink escape) err = %v, want ErrPathDenied", err)
		}

		// Symlink directory inside root -> directory outside root.
		dirEscape := filepath.Join(allowed, "link-outside-dir")
		createSymlinkOrSkip(t, outside, dirEscape)
		if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: filepath.Join(dirEscape, "secret.txt")}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("ReadTextFile(dir symlink escape) err = %v, want ErrPathDenied", err)
		}
		if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{Path: filepath.Join(dirEscape, "new.txt"), Content: "pwn"}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("WriteTextFile(dir symlink escape) err = %v, want ErrPathDenied", err)
		}

		// Relative symlink inside root -> file outside root via ../.
		relEscape := filepath.Join(allowed, "sub", "rel-escape.txt")
		createSymlinkOrSkip(t, filepath.Join("..", "..", "outside", "secret.txt"), relEscape)
		if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: relEscape}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("ReadTextFile(relative symlink escape) err = %v, want ErrPathDenied", err)
		}

		// Symlink directory + `..` traversal must resolve symlink before applying `..`.
		// Build with string concatenation so filepath.Join does not clean `..` beforehand.
		sep := string(filepath.Separator)
		symlinkDotDot := dirEscape + sep + ".." + sep + "outside" + sep + "secret.txt"
		if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: symlinkDotDot}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("ReadTextFile(symlink + ..) err = %v, want ErrPathDenied", err)
		}

		// Dangling symlink inside root -> non-existent file outside root.
		outsideVictim := filepath.Join(outside, "dangling-victim.txt")
		danglingLink := filepath.Join(allowed, "dangling-link.txt")
		createSymlinkOrSkip(t, outsideVictim, danglingLink)
		if _, err := c.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{Path: danglingLink, Content: "pwn"}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("WriteTextFile(dangling symlink escape) err = %v, want ErrPathDenied", err)
		}
		if _, err := os.Stat(outsideVictim); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dangling symlink write created outside file %s", outsideVictim)
		}

		// Symlink inside root -> target also inside root should be allowed.
		insideLink := filepath.Join(allowed, "inside-link.txt")
		createSymlinkOrSkip(t, allowedFile, insideLink)
		resp, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: insideLink})
		if err != nil {
			t.Fatalf("ReadTextFile(inside symlink) error: %v", err)
		}
		if resp.Content != "line1\nline2\nline3\nline4\n" {
			t.Fatalf("ReadTextFile(inside symlink) content = %q", resp.Content)
		}

		// Symlink loop must fail closed.
		loopA := filepath.Join(allowed, "loop-a")
		loopB := filepath.Join(allowed, "loop-b")
		createSymlinkOrSkip(t, loopB, loopA)
		createSymlinkOrSkip(t, loopA, loopB)
		if _, err := c.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: loopA}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("ReadTextFile(symlink loop) err = %v, want ErrPathDenied", err)
		}
	})

	t.Run("custom_authorizer_can_allow_read_and_deny_write", func(t *testing.T) {
		var mu sync.Mutex
		var seenOps []FileOp
		readOnlyAuth := PathAuthorizerFunc(func(ctx context.Context, op FileOp, path string) error {
			mu.Lock()
			seenOps = append(seenOps, op)
			mu.Unlock()
			if op == FileOpWrite {
				return fmt.Errorf("%w: workspace is read-only", ErrPathDenied)
			}
			return auth.AuthorizePath(ctx, op, path)
		})
		roCfg := DefaultConnectionConfig()
		roCfg.Cwd = allowed
		roCfg.PathAuthorizer = readOnlyAuth
		roClient := NewClient(roCfg)

		if _, err := roClient.client.ReadTextFile(context.Background(), sdk.ReadTextFileRequest{Path: allowedFile}); err != nil {
			t.Fatalf("read-only authorizer blocked read: %v", err)
		}
		if _, err := roClient.client.WriteTextFile(context.Background(), sdk.WriteTextFileRequest{Path: filepath.Join(allowed, "ro.txt"), Content: "x"}); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("read-only authorizer allowed write: err=%v", err)
		}
		if !slices.Equal(seenOps, []FileOp{FileOpRead, FileOpWrite}) {
			t.Fatalf("seenOps = %v, want [read write]", seenOps)
		}
	})
}

func TestEndToEndFakeAgyACPHandshakeStreamingFileGuardsAndPermissions(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	allowedFile := filepath.Join(allowed, "readme.txt")
	if err := os.WriteFile(allowedFile, []byte("cyber-office"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("do-not-read"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("without_authorizer_disables_fs_caps_and_denies_permissions_by_default", func(t *testing.T) {
		recDir := installFakeACPServer(t)

		cfg := DefaultConnectionConfig()
		cfg.Agent = "planner"
		cfg.Cwd = allowed
		cfg.Env = []string{"CO_TEST_FLAG=yes"}

		c := NewClient(cfg)
		ctx := context.Background()
		if err := c.Connect(ctx); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer c.Close()

		// Check recorded argv and env from the real subprocess.
		argvBytes, err := os.ReadFile(filepath.Join(recDir, "argv"))
		if err != nil {
			t.Fatalf("read argv: %v", err)
		}
		argv := strings.Split(strings.TrimSpace(string(argvBytes)), "\n")
		wantArgv := []string{"agy", "acp", "--agent", "planner"}
		if !slices.Equal(argv, wantArgv) {
			t.Fatalf("subprocess argv = %v, want %v", argv, wantArgv)
		}

		envBytes, err := os.ReadFile(filepath.Join(recDir, "env"))
		if err != nil {
			t.Fatalf("read env: %v", err)
		}
		if !strings.Contains(string(envBytes), "CO_TEST_FLAG=yes") {
			t.Fatalf("expected CO_TEST_FLAG=yes in subprocess env")
		}

		// Verify FS capabilities were advertised as false when PathAuthorizer is nil.
		initBytes, err := os.ReadFile(filepath.Join(recDir, "init.json"))
		if err != nil {
			t.Fatalf("read init.json: %v", err)
		}
		var initRec recordedInit
		if err := json.Unmarshal(initBytes, &initRec); err != nil {
			t.Fatalf("unmarshal init.json: %v", err)
		}
		if initRec.ReadTextFile || initRec.WriteTextFile {
			t.Fatalf("FS capabilities = (%v, %v), want (false, false) without PathAuthorizer", initRec.ReadTextFile, initRec.WriteTextFile)
		}

		// Verify streaming updates with agy acp framing.
		ch, err := c.StreamMessage(ctx, &MessageRequest{Message: "ping"})
		if err != nil {
			t.Fatalf("StreamMessage: %v", err)
		}
		msgs := collectStream(t, ch)
		if len(msgs) < 4 || msgs[0].Type != "start" || msgs[len(msgs)-1].Type != "done" {
			t.Fatalf("unexpected stream frames: %+v", msgs)
		}
		if got := joinedText(msgs); got != "hello from agy: ping" {
			t.Fatalf("streamed text = %q, want %q", got, "hello from agy: ping")
		}

		// Verify default deny permission behavior over real ACP wire.
		permCh, err := c.StreamMessage(ctx, &MessageRequest{Message: "perm"})
		if err != nil {
			t.Fatalf("StreamMessage(perm): %v", err)
		}
		permMsgs := collectStream(t, permCh)
		if got := joinedText(permMsgs); got != "PERM:selected:reject-once" {
			t.Fatalf("default permission outcome = %q, want PERM:selected:reject-once", got)
		}

		if err := c.Disconnect(); err != nil {
			t.Fatalf("Disconnect: %v", err)
		}
		if c.IsConnected() {
			t.Fatal("expected IsConnected() == false after Disconnect")
		}
		if _, err := c.StreamMessage(ctx, &MessageRequest{Message: "after-close"}); !errors.Is(err, ErrNotConnected) {
			t.Fatalf("StreamMessage after Disconnect err = %v, want ErrNotConnected", err)
		}
	})

	t.Run("with_authorizer_and_permission_handler_enables_fs_caps_and_enforces_guards", func(t *testing.T) {
		recDir := installFakeACPServer(t)

		auth, err := NewRootPathAuthorizer(allowed)
		if err != nil {
			t.Fatalf("NewRootPathAuthorizer: %v", err)
		}

		var permCalls int
		cfg := DefaultConnectionConfig()
		cfg.Cwd = allowed
		cfg.PathAuthorizer = auth
		cfg.PermissionHandler = PermissionHandlerFunc(func(_ context.Context, req sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
			permCalls++
			return sdk.RequestPermissionResponse{
				Outcome: sdk.NewRequestPermissionOutcomeSelected("allow-once"),
			}, nil
		})

		c := NewClient(cfg)
		ctx := context.Background()
		if err := c.Connect(ctx); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer c.Close()

		// Without Agent set, subprocess should receive only ["agy", "acp"].
		argvBytes, err := os.ReadFile(filepath.Join(recDir, "argv"))
		if err != nil {
			t.Fatalf("read argv: %v", err)
		}
		argv := strings.Split(strings.TrimSpace(string(argvBytes)), "\n")
		wantArgv := []string{"agy", "acp"}
		if !slices.Equal(argv, wantArgv) {
			t.Fatalf("subprocess argv = %v, want %v", argv, wantArgv)
		}

		// Verify FS capabilities were enabled when PathAuthorizer is injected.
		initBytes, err := os.ReadFile(filepath.Join(recDir, "init.json"))
		if err != nil {
			t.Fatalf("read init.json: %v", err)
		}
		var initRec recordedInit
		if err := json.Unmarshal(initBytes, &initRec); err != nil {
			t.Fatalf("unmarshal init.json: %v", err)
		}
		if !initRec.ReadTextFile || !initRec.WriteTextFile {
			t.Fatalf("FS capabilities = (%v, %v), want (true, true) with PathAuthorizer", initRec.ReadTextFile, initRec.WriteTextFile)
		}

		// Allowed read works over ACP wire.
		ch, err := c.StreamMessage(ctx, &MessageRequest{Message: "read:" + allowedFile})
		if err != nil {
			t.Fatalf("StreamMessage(read allowed): %v", err)
		}
		if got := joinedText(collectStream(t, ch)); got != "OK:cyber-office" {
			t.Fatalf("allowed read result = %q, want OK:cyber-office", got)
		}

		// Blocked `../` read escape fails over ACP wire.
		sep := string(filepath.Separator)
		escapeRead := allowed + sep + ".." + sep + "outside" + sep + "secret.txt"
		ch, err = c.StreamMessage(ctx, &MessageRequest{Message: "read:" + escapeRead})
		if err != nil {
			t.Fatalf("StreamMessage(read escape): %v", err)
		}
		if got := joinedText(collectStream(t, ch)); !strings.HasPrefix(got, "ERR:") {
			t.Fatalf("blocked read result = %q, want ERR: prefix", got)
		}

		// Allowed write works over ACP wire.
		newFile := filepath.Join(allowed, "created.txt")
		ch, err = c.StreamMessage(ctx, &MessageRequest{Message: "write:" + newFile + "|hello-world"})
		if err != nil {
			t.Fatalf("StreamMessage(write allowed): %v", err)
		}
		if got := joinedText(collectStream(t, ch)); got != "OK:written" {
			t.Fatalf("allowed write result = %q, want OK:written", got)
		}
		writtenBytes, err := os.ReadFile(newFile)
		if err != nil || string(writtenBytes) != "hello-world" {
			t.Fatalf("written file = (%q, %v), want hello-world", string(writtenBytes), err)
		}

		// Blocked `../` write escape fails over ACP wire and does not touch disk.
		escapeWrite := allowed + sep + ".." + sep + "outside" + sep + "escaped.txt"
		ch, err = c.StreamMessage(ctx, &MessageRequest{Message: "write:" + escapeWrite + "|pwn"})
		if err != nil {
			t.Fatalf("StreamMessage(write escape): %v", err)
		}
		if got := joinedText(collectStream(t, ch)); !strings.HasPrefix(got, "ERR:") {
			t.Fatalf("blocked write result = %q, want ERR: prefix", got)
		}
		if _, err := os.Stat(filepath.Join(outside, "escaped.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("blocked write should not create outside file")
		}

		// Injected PermissionHandler routes approval over ACP wire.
		ch, err = c.StreamMessage(ctx, &MessageRequest{Message: "perm"})
		if err != nil {
			t.Fatalf("StreamMessage(perm): %v", err)
		}
		if got := joinedText(collectStream(t, ch)); got != "PERM:selected:allow-once" {
			t.Fatalf("custom permission outcome = %q, want PERM:selected:allow-once", got)
		}
		if permCalls != 1 {
			t.Fatalf("permCalls = %d, want 1", permCalls)
		}
	})
}
