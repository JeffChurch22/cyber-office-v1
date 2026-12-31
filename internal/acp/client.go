package acp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	config     *ConnectionConfig
	conn       *acp.ClientSideConnection
	connID     uint64
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	procCancel context.CancelFunc
	procDone   chan struct{}
	connected  bool
	mu         sync.RWMutex
	client     acp.Client
	sessionID  string
}

// KiroClient implements the acp.Client interface for permission, file, and session callbacks.
type KiroClient struct {
	pathAuthorizer    PathAuthorizer
	permissionHandler PermissionHandler
	respMu            sync.RWMutex
	respChan          chan<- *StreamingResponse
	streamDone        <-chan struct{}
	connID            uint64
	sessionID         string
}

// connClient tags SessionUpdate notifications with the connection generation that
// produced them so late notifications from a dead process cannot leak into a new stream.
type connClient struct {
	*KiroClient
	connID uint64
}

func (cc connClient) SessionUpdate(ctx context.Context, params acp.SessionNotification) error {
	return cc.KiroClient.sessionUpdateForConn(ctx, cc.connID, params)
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
		hasSelected := resp.Outcome.Selected != nil
		hasCancelled := resp.Outcome.Cancelled != nil
		if hasSelected == hasCancelled {
			return acp.RequestPermissionResponse{}, fmt.Errorf("invalid permission response: outcome must be either selected or cancelled")
		}
		// acp.RequestPermissionResponse.Validate() is a no-op in acp-go-sdk v0.13.5,
		// so verify that a selected optionId is non-empty and was offered.
		if hasSelected {
			optID := resp.Outcome.Selected.OptionId
			if optID == "" || !hasPermissionOption(params.Options, optID) {
				return acp.RequestPermissionResponse{}, fmt.Errorf("invalid permission response: option %q was not offered", optID)
			}
		}
		return resp, nil
	}

	logging.Info("denying permission request by default (no permission handler configured)")
	return defaultDenyPermission(params.Options), nil
}

func hasPermissionOption(options []acp.PermissionOption, id acp.PermissionOptionId) bool {
	for _, opt := range options {
		if opt.OptionId == id {
			return true
		}
	}
	return false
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

	lstat := os.Lstat
	openFile := os.OpenFile
	target := resolved
	if rootAuth, ok := k.pathAuthorizer.(RootConfiningAuthorizer); ok {
		root, rel, err := rootAuth.OpenRootFor(resolved)
		if err != nil {
			return acp.ReadTextFileResponse{}, err
		}
		defer root.Close()
		lstat = root.Lstat
		openFile = root.OpenFile
		target = rel
	}
	if err := ctx.Err(); err != nil {
		return acp.ReadTextFileResponse{}, err
	}

	info, err := lstat(target)
	if err != nil {
		return acp.ReadTextFileResponse{}, fmt.Errorf("inspecting text file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return acp.ReadTextFileResponse{}, fmt.Errorf("%w: refusing to read symlink %q", ErrPathDenied, params.Path)
	}
	if !info.Mode().IsRegular() {
		return acp.ReadTextFileResponse{}, fmt.Errorf("reading text file: %q is not a regular file", params.Path)
	}

	f, err := openFile(target, os.O_RDONLY|openNoFollowNonBlock, 0)
	if err != nil {
		return acp.ReadTextFileResponse{}, fmt.Errorf("reading text file: %w", err)
	}
	defer f.Close()

	info, err = f.Stat()
	if err != nil {
		return acp.ReadTextFileResponse{}, fmt.Errorf("inspecting text file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return acp.ReadTextFileResponse{}, fmt.Errorf("reading text file: %q is not a regular file", params.Path)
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
	if lockAuth, ok := k.pathAuthorizer.(WriteLockingAuthorizer); ok {
		unlock, lockErr := lockAuth.LockWrite(ctx, resolved)
		if lockErr != nil {
			return acp.WriteTextFileResponse{}, lockErr
		}
		defer unlock()
	}
	if err := k.pathAuthorizer.AuthorizePath(ctx, FileOpWrite, resolved); err != nil {
		return acp.WriteTextFileResponse{}, err
	}

	var root *os.Root
	rel := resolved
	if rootAuth, ok := k.pathAuthorizer.(RootConfiningAuthorizer); ok {
		var openErr error
		root, rel, openErr = rootAuth.OpenRootFor(resolved)
		if openErr != nil {
			return acp.WriteTextFileResponse{}, openErr
		}
		defer root.Close()
	}

	if err := writeRegularFile(ctx, root, rel, resolved, params.Path, []byte(params.Content)); err != nil {
		return acp.WriteTextFileResponse{}, err
	}
	return acp.WriteTextFileResponse{}, nil
}

// writeRegularFile writes content to a temp file in the target directory and
// renames it into place so concurrent readers never see a torn file.
// Atomic replace preserves an existing file's permission bits via f.Chmod,
// but does not preserve owner, ACLs, or extended attributes.
func writeRegularFile(ctx context.Context, root *os.Root, rel, fullPath, rawPath string, content []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	lstat := os.Lstat
	mkdirAll := os.MkdirAll
	openFile := os.OpenFile
	rename := os.Rename
	remove := os.Remove
	target := fullPath
	if root != nil {
		lstat = root.Lstat
		mkdirAll = root.MkdirAll
		openFile = root.OpenFile
		rename = root.Rename
		remove = root.Remove
		target = rel
	}

	if dir := filepath.Dir(target); dir != "." {
		if err := mkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("creating parent directory: %w", err)
		}
	}

	perm := os.FileMode(0o644)
	existed := false
	if info, statErr := lstat(target); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: refusing to write through symlink %q", ErrPathDenied, rawPath)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("writing text file: %q is not a regular file", rawPath)
		}
		perm = info.Mode().Perm()
		existed = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspecting target path: %w", statErr)
	}

	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Errorf("generating temp filename: %w", err)
	}
	tmpPath := filepath.Join(filepath.Dir(target), ".acp-tmp-"+hex.EncodeToString(rnd[:]))
	f, err := openFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY|openNoFollowNonBlock, perm)
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = remove(tmpPath)
		return fmt.Errorf("writing text file: %w", err)
	}
	if existed {
		// Restore exact existing mode so process umask does not strip group/other bits.
		if err := f.Chmod(perm); err != nil {
			_ = f.Close()
			_ = remove(tmpPath)
			return fmt.Errorf("restoring file mode: %w", err)
		}
	}
	if err := f.Close(); err != nil {
		_ = remove(tmpPath)
		return fmt.Errorf("closing temp file: %w", err)
	}
	if err := rename(tmpPath, target); err != nil {
		_ = remove(tmpPath)
		return fmt.Errorf("replacing text file: %w", err)
	}
	return nil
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
	if limit != nil && *limit < end-start {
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
	return k.sessionUpdateForConn(ctx, 0, params)
}

func (k *KiroClient) sessionUpdateForConn(ctx context.Context, connID uint64, params acp.SessionNotification) error {
	u := params.Update
	switch {
	case u.AgentMessageChunk != nil:
		content := u.AgentMessageChunk.Content
		if content.Text != nil {
			logging.Debug("agent message chunk received", "text_length", len(content.Text.Text))
			k.respMu.RLock()
			ch := k.respChan
			done := k.streamDone
			activeConn := k.connID
			activeSession := k.sessionID
			if ch != nil && (connID == 0 || activeConn == connID) && (activeSession == "" || string(params.SessionId) == activeSession) {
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
			} else if ch == nil {
				logging.Warn("agent message chunk received but no response channel available")
			} else {
				logging.Debug("dropping stale agent message chunk", "conn_id", connID, "active_conn_id", activeConn, "session_id", params.SessionId, "active_session_id", activeSession)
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

// NewKiroClient constructs a KiroClient with normalized PathAuthorizer and
// PermissionHandler callbacks so external callers and tests can invoke
// ReadTextFile and WriteTextFile directly.
func NewKiroClient(pathAuth PathAuthorizer, permHandler PermissionHandler) *KiroClient {
	return &KiroClient{
		pathAuthorizer:    normalizePathAuthorizer(pathAuth),
		permissionHandler: normalizePermissionHandler(permHandler),
	}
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
	cfgCopy.PathAuthorizer = normalizePathAuthorizer(cfgCopy.PathAuthorizer)
	cfgCopy.PermissionHandler = normalizePermissionHandler(cfgCopy.PermissionHandler)

	return &KiroACPClient{
		config:    &cfgCopy,
		connected: false,
		client: &KiroClient{
			pathAuthorizer:    cfgCopy.PathAuthorizer,
			permissionHandler: cfgCopy.PermissionHandler,
		},
	}
}

func isTypedNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func normalizePathAuthorizer(a PathAuthorizer) PathAuthorizer {
	if isTypedNil(a) {
		return nil
	}
	return a
}

func normalizePermissionHandler(h PermissionHandler) PermissionHandler {
	if isTypedNil(h) {
		return nil
	}
	return h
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
	if err := ctx.Err(); err != nil {
		return err
	}

	// Give the subprocess its own lifetime context so a caller's per-turn context
	// ending does not kill the live ACP connection; Disconnect cancels it on forced exit.
	procCtx, procCancel := context.WithCancel(context.Background())
	cmd := c.command(procCtx)

	// Get pipes for stdin/stdout communication
	stdin, err := cmd.StdinPipe()
	if err != nil {
		procCancel()
		logging.Error("failed to create stdin pipe", "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		procCancel()
		logging.Error("failed to create stdout pipe", "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to create stdout pipe: %w", err)
	}
	cmd.Stdout = stdoutW

	logging.Debug("starting agy acp process", "binary", binary, "agent", c.config.Agent)

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdoutW.Close()
		_ = stdoutR.Close()
		procCancel()
		logging.Error("failed to start agy acp", "binary", binary, "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to start agy acp: %w", err)
	}
	// Close the parent's write end so stdoutR hits EOF once the child exits.
	_ = stdoutW.Close()

	logging.Debug("creating ACP connection", "agent", c.config.Agent, "protocol_version", acp.ProtocolVersionNumber)

	c.connID++
	connID := c.connID
	var sdkClient acp.Client = c.client
	if kc, ok := c.client.(*KiroClient); ok {
		sdkClient = connClient{KiroClient: kc, connID: connID}
	}
	conn := acp.NewClientSideConnection(sdkClient, stdin, stdoutR)

	initCtx := ctx
	if c.config.ConnectionTimeout > 0 {
		var initCancel context.CancelFunc
		initCtx, initCancel = context.WithTimeout(ctx, c.config.ConnectionTimeout)
		defer initCancel()
	}

	allowFS := c.config.PathAuthorizer != nil
	_, err = conn.Initialize(initCtx, acp.InitializeRequest{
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
		procCancel()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = stdoutR.Close()
		if ctxErr := initCtx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}
		logging.Error("failed to initialize ACP connection", "agent", c.config.Agent, "error", err)
		return fmt.Errorf("failed to initialize ACP connection: %w", err)
	}

	procDone := make(chan struct{})
	c.conn = conn
	c.cmd = cmd
	c.stdin = stdin
	c.procCancel = procCancel
	c.procDone = procDone
	c.connected = true

	go c.watchProcess(cmd, conn, stdin, stdoutR, procCancel, procDone)

	logging.Info("ACP connection established successfully", "agent", c.config.Agent)
	return nil
}

// watchProcess waits for the ACP subprocess to exit, releases its context, and
// clears connection state if this process is still the active connection.
// stdoutR is closed only after conn.Done() so cmd.Wait never cuts off trailing bytes.
func (c *KiroACPClient) watchProcess(cmd *exec.Cmd, conn *acp.ClientSideConnection, stdin io.WriteCloser, stdoutR *os.File, procCancel context.CancelFunc, procDone chan struct{}) {
	if err := cmd.Wait(); err != nil {
		logging.Warn("ACP process exited with error", "error", err)
	} else {
		logging.Debug("ACP process exited gracefully")
	}
	procCancel()
	_ = stdin.Close()

	c.mu.Lock()
	if c.cmd == cmd {
		c.cmd = nil
		c.conn = nil
		c.stdin = nil
		c.procCancel = nil
		c.procDone = nil
		c.sessionID = ""
		c.connected = false
	}
	c.mu.Unlock()
	close(procDone)

	<-conn.Done()
	_ = stdoutR.Close()
}

// Disconnect closes the connection to the ACP server.
func (c *KiroACPClient) Disconnect() error {
	c.mu.Lock()
	logging.Info("disconnecting ACP connection")

	if !c.connected {
		c.mu.Unlock()
		logging.Debug("already disconnected")
		return nil
	}

	cmd := c.cmd
	stdin := c.stdin
	procCancel := c.procCancel
	procDone := c.procDone

	c.cmd = nil
	c.conn = nil
	c.stdin = nil
	c.procCancel = nil
	c.procDone = nil
	c.sessionID = ""
	c.connected = false
	// Release c.mu before waiting so watchProcess cannot deadlock clearing state.
	c.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}

	if cmd != nil && cmd.Process != nil && procDone != nil {
		logging.Debug("terminating ACP process", "pid", cmd.Process.Pid)

		// Closing stdin lets the ACP server exit cleanly on EOF across all OSes.
		// Signal SIGTERM as a follow-up on platforms that support it.
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			// On Windows, SIGTERM is unsupported; give EOF a brief moment before Kill.
			select {
			case <-procDone:
			case <-time.After(250 * time.Millisecond):
				if procCancel != nil {
					procCancel()
				}
				_ = cmd.Process.Kill()
				<-procDone
			}
		} else {
			select {
			case <-procDone:
				logging.Debug("process exited gracefully")
			case <-time.After(3 * time.Second):
				logging.Warn("graceful shutdown timeout, force killing process")
				if procCancel != nil {
					procCancel()
				}
				_ = cmd.Process.Kill()
				<-procDone
			}
		}
	} else if procCancel != nil {
		procCancel()
	}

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
	connID := c.connID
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
			kiroClient.connID = connID
			kiroClient.sessionID = sessionID
			kiroClient.respMu.Unlock()
			defer func() {
				// Close streamDone first to unblock any active SessionUpdate send,
				// then take the write lock so no sender can touch respChan after close.
				close(streamDone)
				kiroClient.clearStreamSlot(streamDone)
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
			sendTerminal(streamCtx, respChan, &StreamingResponse{
				Type:      "error",
				Error:     fmt.Sprintf("failed to send prompt: %v", promptErr),
				Timestamp: time.Now(),
			})
			return
		}

		// The ACP SDK's notification barrier guarantees all SessionUpdate
		// callbacks (which forward text chunks to respChan) have completed
		// by the time Prompt() returns. Send the completion signal.
		logging.Info("streaming completed", "session_id", sessionID)
		sendTerminal(streamCtx, respChan, &StreamingResponse{
			Type:      "done",
			Content:   "",
			Timestamp: time.Now(),
		})
	}()

	return respChan, nil
}

// sendTerminal delivers a terminal stream frame immediately whenever ch has buffer
// space, and only escapes on ctx.Done() if ch is full.
func sendTerminal(ctx context.Context, ch chan<- *StreamingResponse, msg *StreamingResponse) {
	select {
	case ch <- msg:
		return
	default:
	}
	select {
	case ch <- msg:
	case <-ctx.Done():
	}
}

// clearStreamSlot clears the active stream channel only if streamDone still owns it.
func (k *KiroClient) clearStreamSlot(streamDone <-chan struct{}) {
	k.respMu.Lock()
	if k.streamDone == streamDone {
		k.respChan = nil
		k.streamDone = nil
		k.connID = 0
		k.sessionID = ""
	}
	k.respMu.Unlock()
}

// Close closes the client and cleans up resources.
func (c *KiroACPClient) Close() error {
	return c.Disconnect()
}

// Ensure KiroACPClient implements Client interface
var _ Client = (*KiroACPClient)(nil)
var _ acp.Client = (*KiroClient)(nil)
