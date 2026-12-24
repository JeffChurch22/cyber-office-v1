package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/acp-go-sdk"
	"github.com/jbrinkman/kairon/internal/kaironbin"
	"github.com/jbrinkman/kairon/internal/logging"
)

const (
	// maxTextFileBytes caps single file reads and writes over ACP to avoid OOM.
	maxTextFileBytes = 10 << 20 // 10 MiB
)

// newACPCommand builds the subprocess command. Tests swap this to run an
// in-binary fake ACP server instead of a real `agy` binary.
var newACPCommand = func(ctx context.Context, binary string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, binary, args...)
}

// KiroACPClient implements the Client interface using the official ACP SDK.
type KiroACPClient struct {
	config    *ConnectionConfig
	conn      *acp.ClientSideConnection
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	connected bool
	mu        sync.RWMutex
	client    acp.Client
	sessionID string
}

// KiroClient implements the acp.Client interface for permission, file, and session callbacks.
type KiroClient struct {
	pathAuthorizer    PathAuthorizer
	permissionHandler PermissionHandler
	respMu            sync.RWMutex
	respChan          chan<- *StreamingResponse
	streamDone        <-chan struct{}
}

// RequestPermission routes permission requests to the injected PermissionHandler.
// When no handler is set, it denies by default (selecting a reject option if offered,
// or returning a cancelled outcome).
func (k *KiroClient) RequestPermission(ctx context.Context, params acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	logging.Debug("permission request received", "options_count", len(params.Options))

	if k.permissionHandler != nil {
		resp, err := k.permissionHandler.HandlePermission(ctx, params)
		if err != nil {
			return acp.RequestPermissionResponse{}, err
		}
		if resp.Outcome.Selected == nil && resp.Outcome.Cancelled == nil {
			return acp.RequestPermissionResponse{}, fmt.Errorf("invalid permission response: outcome must be selected or cancelled")
		}
		if err := resp.Validate(); err != nil {
			return acp.RequestPermissionResponse{}, fmt.Errorf("invalid permission response: %w", err)
		}
		return resp, nil
	}

	logging.Info("denying permission request by default (no permission handler configured)")
	return defaultDenyPermission(params.Options), nil
}

// defaultDenyPermission picks a reject option when offered, or cancels the prompt.
func defaultDenyPermission(options []acp.PermissionOption) acp.RequestPermissionResponse {
	for _, kind := range []acp.PermissionOptionKind{
		acp.PermissionOptionKindRejectOnce,
		acp.PermissionOptionKindRejectAlways,
	} {
		for _, opt := range options {
			if opt.Kind == kind {
				return acp.RequestPermissionResponse{
					Outcome: acp.NewRequestPermissionOutcomeSelected(opt.OptionId),
				}
			}
		}
	}
	return acp.RequestPermissionResponse{
		Outcome: acp.NewRequestPermissionOutcomeCancelled(),
	}
}

// ReadTextFile reads a text file after resolving symlinks and checking PathAuthorizer.
// Fails closed when no PathAuthorizer is configured or when access is denied.
func (k *KiroClient) ReadTextFile(ctx context.Context, params acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	if k.pathAuthorizer == nil {
		return acp.ReadTextFileResponse{}, fmt.Errorf("%w: no path authorizer configured", ErrPathDenied)
	}
	if params.Line != nil && *params.Line < 1 {
		return acp.ReadTextFileResponse{}, fmt.Errorf("invalid line number %d: must be >= 1", *params.Line)
	}
	if params.Limit != nil && *params.Limit < 0 {
		return acp.ReadTextFileResponse{}, fmt.Errorf("invalid line limit %d: must be >= 0", *params.Limit)
	}

	resolved, err := resolvePath(params.Path)
	if err != nil {
		return acp.ReadTextFileResponse{}, err
	}
	if err := k.pathAuthorizer.AuthorizePath(ctx, FileOpRead, resolved); err != nil {
		return acp.ReadTextFileResponse{}, err
	}

	f, err := os.Open(resolved)
	if err != nil {
		return acp.ReadTextFileResponse{}, fmt.Errorf("reading text file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return acp.ReadTextFileResponse{}, fmt.Errorf("inspecting text file: %w", err)
	}
	if info.IsDir() {
		return acp.ReadTextFileResponse{}, fmt.Errorf("reading text file: %q is a directory", params.Path)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxTextFileBytes+1))
	if err != nil {
		return acp.ReadTextFileResponse{}, fmt.Errorf("reading text file: %w", err)
	}
	if len(data) > maxTextFileBytes {
		return acp.ReadTextFileResponse{}, fmt.Errorf("reading text file: file exceeds %d byte limit", maxTextFileBytes)
	}

	content := sliceLines(string(data), params.Line, params.Limit)
	return acp.ReadTextFileResponse{Content: content}, nil
}

// WriteTextFile writes a text file after resolving symlinks and checking PathAuthorizer.
// Fails closed when no PathAuthorizer is configured or when access is denied.
func (k *KiroClient) WriteTextFile(ctx context.Context, params acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	if k.pathAuthorizer == nil {
		return acp.WriteTextFileResponse{}, fmt.Errorf("%w: no path authorizer configured", ErrPathDenied)
	}
	if len(params.Content) > maxTextFileBytes {
		return acp.WriteTextFileResponse{}, fmt.Errorf("writing text file: content exceeds %d byte limit", maxTextFileBytes)
	}

	resolved, err := resolvePath(params.Path)
	if err != nil {
		return acp.WriteTextFileResponse{}, err
	}
	if err := k.pathAuthorizer.AuthorizePath(ctx, FileOpWrite, resolved); err != nil {
		return acp.WriteTextFileResponse{}, err
	}

	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return acp.WriteTextFileResponse{}, fmt.Errorf("creating parent directory: %w", err)
	}

	if info, statErr := os.Lstat(resolved); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return acp.WriteTextFileResponse{}, fmt.Errorf("%w: refusing to write through symlink %q", ErrPathDenied, params.Path)
		}
		if info.IsDir() {
			return acp.WriteTextFileResponse{}, fmt.Errorf("writing text file: %q is a directory", params.Path)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return acp.WriteTextFileResponse{}, fmt.Errorf("inspecting target path: %w", statErr)
	}

	if err := os.WriteFile(resolved, []byte(params.Content), 0o644); err != nil {
		return acp.WriteTextFileResponse{}, fmt.Errorf("writing text file: %w", err)
	}
	return acp.WriteTextFileResponse{}, nil
}

// sliceLines returns the requested 1-based line range while keeping original line endings.
func sliceLines(content string, line, limit *int) string {
	if line == nil && limit == nil {
		return content
	}
	if limit != nil && *limit == 0 {
		return ""
	}
	lines := splitKeepingNewlines(content)
	start := 0
	if line != nil {
		start = *line - 1
	}
	if start >= len(lines) {
		return ""
	}
	end := len(lines)
	if limit != nil && start+*limit < end {
		end = start + *limit
	}
	return strings.Join(lines[start:end], "")
}

func splitKeepingNewlines(s string) []string {
	if s == "" {
		return nil
	}
	var lines []string
	for len(s) > 0 {
		idx := strings.IndexByte(s, '\n')
		if idx < 0 {
			lines = append(lines, s)
			break
		}
		lines = append(lines, s[:idx+1])
		s = s[idx+1:]
	}
	return lines
}

// SessionUpdate handles session update notifications.
func (k *KiroClient) SessionUpdate(ctx context.Context, params acp.SessionNotification) error {
	u := params.Update
	switch {
	case u.AgentMessageChunk != nil:
		content := u.AgentMessageChunk.Content
		if content.Text != nil {
			logging.Debug("agent message chunk received", "text_length", len(content.Text.Text))
			k.respMu.RLock()
			ch := k.respChan
			done := k.streamDone
			if ch != nil {
				msg := &StreamingResponse{
					Type:      "text",
					Content:   content.Text.Text,
					Timestamp: time.Now(),
				}
				select {
				case ch <- msg:
				case <-ctx.Done():
				case <-done:
				}
			} else {
				logging.Warn("agent message chunk received but no response channel available")
			}
			k.respMu.RUnlock()
		}
	case u.ToolCall != nil:
		logging.Debug("tool call received")
	case u.ToolCallUpdate != nil:
		logging.Debug("tool call update received")
	case u.Plan != nil:
		logging.Debug("plan update received")
	case u.AgentThoughtChunk != nil:
		logging.Debug("agent thought chunk received")
	}
	return nil
}

// CreateTerminal handles terminal creation requests.
func (k *KiroClient) CreateTerminal(ctx context.Context, params acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, fmt.Errorf("terminal operations not supported in planning mode")
}

// KillTerminal handles terminal kill requests.
func (k *KiroClient) KillTerminal(ctx context.Context, params acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, fmt.Errorf("terminal operations not supported in planning mode")
}

// TerminalOutput handles terminal output requests.
func (k *KiroClient) TerminalOutput(ctx context.Context, params acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, fmt.Errorf("terminal operations not supported in planning mode")
}

// ReleaseTerminal handles terminal release requests.
func (k *KiroClient) ReleaseTerminal(ctx context.Context, params acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, fmt.Errorf("terminal operations not supported in planning mode")
}

// WaitForTerminalExit handles terminal exit wait requests.
func (k *KiroClient) WaitForTerminalExit(ctx context.Context, params acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, fmt.Errorf("terminal operations not supported in planning mode")
}

// NewClient creates a new ACP client instance.
func NewClient(config *ConnectionConfig) *KiroACPClient {
	if config == nil {
		config = DefaultConnectionConfig()
	}
	cfgCopy := *config
	if len(config.Env) > 0 {
		cfgCopy.Env = append([]string(nil), config.Env...)
	}

	return &KiroACPClient{
		config:    &cfgCopy,
		connected: false,
		client: &KiroClient{
			pathAuthorizer:    cfgCopy.PathAuthorizer,
			permissionHandler: cfgCopy.PermissionHandler,
		},
	}
}

// command builds, without starting it, the `agy acp` subprocess for the configured
// binary, optional agent, working directory, and environment.
func (c *KiroACPClient) command(ctx context.Context) *exec.Cmd {
	binary := strings.TrimSpace(c.config.BinaryPath)
	if binary == "" {
		binary = DefaultBinaryPath
	}

	args := []string{"acp"}
	if agent := strings.TrimSpace(c.config.Agent); agent != "" {
		args = append(args, "--agent", agent)
	}

	cmd := newACPCommand(ctx, binary, args)
	if c.config.Cwd != "" {
		cmd.Dir = c.config.Cwd
	}
	cmd.Env = buildCommandEnv(cmd.Env, c.config.Env)
	return cmd
}

// buildCommandEnv merges any base env (or os.Environ when nil) with configured
// overrides, then applies kaironbin so the running kairon binary stays first on PATH.
func buildCommandEnv(base, extra []string) []string {
	if len(base) == 0 && len(extra) == 0 {
		return kaironbin.Environ()
	}
	if len(base) == 0 {
		base = os.Environ()
	}
	merged := make([]string, 0, len(base)+len(extra))
	indexByKey := make(map[string]int, len(base)+len(extra))

	setKV := func(kv string) {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			return
		}
		if idx, exists := indexByKey[key]; exists {
			merged[idx] = kv
			return
		}
		indexByKey[key] = len(merged)
		merged = append(merged, kv)
	}

	for _, kv := range base {
		setKV(kv)
	}
	for _, kv := range extra {
		setKV(kv)
	}
	return kaironbin.Apply(merged)
}

// Connect establishes a connection to the ACP server via `agy acp`.
func (c *KiroACPClient) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := ValidateConnectionConfig(c.config); err != nil {
		logging.Error("invalid connection configuration", "error", err)
		return err
	}

	binary := strings.TrimSpace(c.config.BinaryPath)
	if binary == "" {
		binary = DefaultBinaryPath
	}
	logging.Info("attempting ACP connection", "agy_binary", binary, "agent", c.config.Agent)

	if c.connected {
		logging.Warn("already connected to ACP", "agent", c.config.Agent)
		return ErrAlreadyConnected
	}

	cmd := c.command(ctx)

	// Get pipes for stdin/stdout communication
	stdin, err := cmd.StdinPipe()
	if err != nil {
		logging.Error("failed to create stdin pipe", "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		logging.Error("failed to create stdout pipe", "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to create stdout pipe: %w", err)
	}

	logging.Debug("starting agy acp process", "binary", binary, "agent", c.config.Agent)

	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		logging.Error("failed to start agy acp", "binary", binary, "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to start agy acp: %w", err)
	}

	logging.Debug("creating ACP connection", "agent", c.config.Agent, "protocol_version", acp.ProtocolVersionNumber)

	conn := acp.NewClientSideConnection(c.client, stdin, stdout)

	allowFS := c.config.PathAuthorizer != nil
	_, err = conn.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{
			Fs: acp.FileSystemCapabilities{
				ReadTextFile:  allowFS,
				WriteTextFile: allowFS,
			},
		},
	})
	if err != nil {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		logging.Error("failed to initialize ACP connection", "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to initialize ACP connection: %w", err)
	}

	c.conn = conn
	c.cmd = cmd
	c.stdin = stdin
	c.connected = true

	logging.Info("ACP connection established successfully", "agent", c.config.Agent)
	return nil
}

// Disconnect closes the connection to the ACP server.
func (c *KiroACPClient) Disconnect() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	logging.Info("disconnecting ACP connection")

	if !c.connected {
		logging.Debug("already disconnected")
		return nil
	}

	if c.stdin != nil {
		_ = c.stdin.Close()
		c.stdin = nil
	}

	if c.cmd != nil && c.cmd.Process != nil {
		logging.Debug("terminating ACP process", "pid", c.cmd.Process.Pid)

		done := make(chan error, 1)
		go func() {
			done <- c.cmd.Wait()
		}()

		// Closing stdin lets the ACP server exit cleanly on EOF across all OSes.
		// Signal SIGTERM as a follow-up on platforms that support it.
		if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			// On Windows, SIGTERM is unsupported; give EOF a brief moment before Kill.
			select {
			case <-done:
			case <-time.After(250 * time.Millisecond):
				_ = c.cmd.Process.Kill()
				<-done
			}
		} else {
			select {
			case err := <-done:
				if err != nil {
					logging.Warn("process exited with error", "error", err)
				} else {
					logging.Debug("process exited gracefully")
				}
			case <-time.After(3 * time.Second):
				logging.Warn("graceful shutdown timeout, force killing process")
				_ = c.cmd.Process.Kill()
				<-done
			}
		}

		c.cmd = nil
	}

	c.conn = nil
	c.sessionID = ""
	c.connected = false

	logging.Info("ACP connection closed")
	return nil
}

// IsConnected returns true if connected to the ACP server.
func (c *KiroACPClient) IsConnected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.connected
}

// SendMessage sends a message to an agent and returns the response.
func (c *KiroACPClient) SendMessage(ctx context.Context, req *MessageRequest) (*MessageResponse, error) {
	logging.Info("sending ACP message", "agent", req.Agent, "message_length", len(req.Message), "streaming", req.Streaming)

	if err := ValidateMessageRequest(req); err != nil {
		logging.Error("invalid message request", "error", err)
		return nil, err
	}

	c.mu.RLock()
	if !c.connected || c.conn == nil {
		c.mu.RUnlock()
		logging.Error("not connected to ACP")
		return nil, ErrNotConnected
	}
	conn := c.conn
	sessionID := c.sessionID
	c.mu.RUnlock()

	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	if sessionID == "" {
		c.mu.Lock()
		if c.sessionID == "" {
			logging.Debug("creating ACP session", "cwd", c.config.Cwd)
			sessionResp, err := conn.NewSession(ctx, acp.NewSessionRequest{
				Cwd:        c.config.Cwd,
				McpServers: []acp.McpServer{},
			})
			if err != nil {
				c.mu.Unlock()
				logging.Error("failed to create ACP session", "error", err)
				return nil, fmt.Errorf("failed to create session: %w", err)
			}
			c.sessionID = string(sessionResp.SessionId)
			logging.Info("ACP session created", "session_id", c.sessionID)
		}
		sessionID = c.sessionID
		c.mu.Unlock()
	} else {
		logging.Debug("reusing existing ACP session", "session_id", sessionID)
	}

	logging.Debug("sending prompt to ACP", "session_id", sessionID)

	_, err := conn.Prompt(ctx, acp.PromptRequest{
		SessionId: acp.SessionId(sessionID),
		Prompt:    []acp.ContentBlock{acp.TextBlock(req.Message)},
	})
	if err != nil {
		logging.Error("failed to send prompt", "session_id", sessionID, "error", err)
		return nil, fmt.Errorf("failed to send prompt: %w", err)
	}

	logging.Info("ACP message sent successfully", "session_id", sessionID)

	response := &MessageResponse{
		Success:   true,
		Message:   "Message sent successfully. Response will be received via session updates.",
		Timestamp: time.Now(),
		Metadata: map[string]interface{}{
			"session_id": sessionID,
			"agent":      req.Agent,
		},
	}

	return response, nil
}

// StreamMessage sends a message to an agent and returns a streaming response.
func (c *KiroACPClient) StreamMessage(ctx context.Context, req *MessageRequest) (<-chan *StreamingResponse, error) {
	logging.Info("starting ACP stream message", "agent", req.Agent, "message_length", len(req.Message))

	if err := ValidateMessageRequest(req); err != nil {
		logging.Error("invalid stream message request", "error", err)
		return nil, err
	}

	c.mu.RLock()
	if !c.connected || c.conn == nil {
		c.mu.RUnlock()
		logging.Error("not connected to ACP for streaming")
		return nil, ErrNotConnected
	}
	conn := c.conn
	sessionID := c.sessionID
	c.mu.RUnlock()

	respChan := make(chan *StreamingResponse, 10)

	go func() {
		defer func() {
			logging.Debug("closing stream response channel")
			close(respChan)
		}()

		streamCtx := ctx
		if req.Timeout > 0 {
			var cancel context.CancelFunc
			streamCtx, cancel = context.WithTimeout(ctx, req.Timeout)
			defer cancel()
		}

		if sessionID == "" {
			c.mu.Lock()
			if c.sessionID == "" {
				logging.Debug("creating streaming ACP session", "cwd", c.config.Cwd)
				sessionResp, err := conn.NewSession(streamCtx, acp.NewSessionRequest{
					Cwd:        c.config.Cwd,
					McpServers: []acp.McpServer{},
				})
				if err != nil {
					c.mu.Unlock()
					logging.Error("failed to create streaming session", "error", err)
					respChan <- &StreamingResponse{
						Type:      "error",
						Error:     fmt.Sprintf("failed to create session: %v", err),
						Timestamp: time.Now(),
					}
					return
				}
				c.sessionID = string(sessionResp.SessionId)
				logging.Info("streaming ACP session created", "session_id", c.sessionID)
			}
			sessionID = c.sessionID
			c.mu.Unlock()
		} else {
			logging.Debug("reusing existing session for streaming", "session_id", sessionID)
		}

		if kiroClient, ok := c.client.(*KiroClient); ok {
			streamDone := make(chan struct{})
			kiroClient.respMu.Lock()
			kiroClient.respChan = respChan
			kiroClient.streamDone = streamDone
			kiroClient.respMu.Unlock()
			defer func() {
				// Close streamDone first to unblock any active SessionUpdate send,
				// then take the write lock so no sender can touch respChan after close.
				close(streamDone)
				kiroClient.respMu.Lock()
				kiroClient.respChan = nil
				kiroClient.streamDone = nil
				kiroClient.respMu.Unlock()
			}()
		}

		logging.Debug("sending stream start event", "session_id", sessionID)
		respChan <- &StreamingResponse{
			Type:      "start",
			Content:   "Starting streaming response...",
			Timestamp: time.Now(),
		}

		logging.Debug("sending prompt for streaming", "session_id", sessionID)

		_, promptErr := conn.Prompt(streamCtx, acp.PromptRequest{
			SessionId: acp.SessionId(sessionID),
			Prompt:    []acp.ContentBlock{acp.TextBlock(req.Message)},
		})
		if promptErr != nil {
			logging.Error("streaming prompt failed", "session_id", sessionID, "error", promptErr)
			respChan <- &StreamingResponse{
				Type:      "error",
				Error:     fmt.Sprintf("failed to send prompt: %v", promptErr),
				Timestamp: time.Now(),
			}
			return
		}

		// The ACP SDK's notification barrier guarantees all SessionUpdate
		// callbacks (which forward text chunks to respChan) have completed
		// by the time Prompt() returns. Send the completion signal.
		logging.Info("streaming completed", "session_id", sessionID)
		respChan <- &StreamingResponse{
			Type:      "done",
			Content:   "",
			Timestamp: time.Now(),
		}
	}()

	return respChan, nil
}

// Close closes the client and cleans up resources.
func (c *KiroACPClient) Close() error {
	return c.Disconnect()
}

// Ensure KiroACPClient implements Client interface
var _ Client = (*KiroACPClient)(nil)
var _ acp.Client = (*KiroClient)(nil)
