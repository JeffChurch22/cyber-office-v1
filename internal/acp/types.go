package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/acp-go-sdk"
)

// DefaultBinaryPath is the default CLI executable used to start an ACP server.
const DefaultBinaryPath = "agy"

// Common errors
var (
	ErrNotConnected          = errors.New("not connected to ACP server")
	ErrAlreadyConnected      = errors.New("already connected to ACP server")
	ErrConnectionFailed      = errors.New("failed to connect to ACP server")
	ErrInvalidRequest        = errors.New("invalid request")                  // Use for MessageRequest validation
	ErrInvalidConfig         = errors.New("invalid connection configuration") // Use for ConnectionConfig validation
	ErrInvalidBinary         = errors.New("invalid ACP binary path")
	ErrMissingConfigAgent    = errors.New("agent name is required in connection configuration")
	ErrMissingAgent          = errors.New("agent name is required")
	ErrMissingMessage        = errors.New("message is required")
	ErrInvalidResponseFormat = errors.New("response format must be 'json' or 'text'")
	ErrRequestTimeout        = errors.New("request timed out")
	ErrStreamingFailed       = errors.New("streaming failed")
	ErrAuthenticationFailed  = errors.New("authentication failed")
	ErrPathDenied            = errors.New("file path access denied")
)

// FileOp describes the kind of file access requested by an ACP agent.
type FileOp string

const (
	// FileOpRead represents an fs/read_text_file request.
	FileOpRead FileOp = "read"
	// FileOpWrite represents an fs/write_text_file request.
	FileOpWrite FileOp = "write"
)

// PathAuthorizer checks whether an ACP agent may read or write a resolved file path.
// Returning a non-nil error denies access.
// Implementations that also satisfy RootConfiningAuthorizer receive os.OpenRoot
// operation-time confinement; other custom implementations rely on resolvePath
// plus Lstat, O_NOFOLLOW/O_NONBLOCK, and regular-file checks without root-handle
// confinement.
type PathAuthorizer interface {
	AuthorizePath(ctx context.Context, op FileOp, path string) error
}

// RootConfiningAuthorizer is an optional PathAuthorizer extension that
// provides an os.Root handle and root-relative target path so ReadTextFile
// and WriteTextFile stay confined against TOCTOU symlink swaps.
type RootConfiningAuthorizer interface {
	PathAuthorizer
	OpenRootFor(resolved string) (*os.Root, string, error)
}

// WriteLockingAuthorizer is an optional PathAuthorizer extension that acquires
// a write lock around WriteTextFile so concurrent revocation cannot archive
// and remove a worktree before an authorized write commits.
type WriteLockingAuthorizer interface {
	PathAuthorizer
	LockWrite(ctx context.Context, resolved string) (func(), error)
}

// PathAuthorizerFunc adapts a plain function to PathAuthorizer.
type PathAuthorizerFunc func(ctx context.Context, op FileOp, path string) error

// AuthorizePath calls f(ctx, op, path), or denies access when f is nil.
func (f PathAuthorizerFunc) AuthorizePath(ctx context.Context, op FileOp, path string) error {
	if f == nil {
		return fmt.Errorf("%w: no path authorizer configured", ErrPathDenied)
	}
	return f(ctx, op, path)
}

// PermissionHandler decides how to answer an agent's permission request.
// When nil on a client, RequestPermission denies requests by default.
type PermissionHandler interface {
	HandlePermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error)
}

// PermissionHandlerFunc adapts a plain function to PermissionHandler.
type PermissionHandlerFunc func(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error)

// HandlePermission calls f(ctx, req), or denies by default when f is nil.
func (f PermissionHandlerFunc) HandlePermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if f == nil {
		return defaultDenyPermission(req.Options), nil
	}
	return f(ctx, req)
}

// MessageRequest represents a request to send a message to an ACP agent.
type MessageRequest struct {
	// Agent is the name of the agent to communicate with.
	Agent string `json:"agent"`

	// Message is the text message to send to the agent.
	Message string `json:"message"`

	// Context provides additional context for the message.
	Context map[string]interface{} `json:"context,omitempty"`

	// Streaming indicates if the response should be streamed.
	Streaming bool `json:"streaming,omitempty"`

	// ResponseFormat specifies the expected response format ("json" or "text").
	ResponseFormat string `json:"response_format,omitempty"`

	// Timeout for the request.
	Timeout time.Duration `json:"timeout,omitempty"`
}

// MessageResponse represents a response from an ACP agent.
type MessageResponse struct {
	// Success indicates if the request was successful.
	Success bool `json:"success"`

	// Message contains the response text from the agent.
	Message string `json:"message,omitempty"`

	// Data contains structured response data when ResponseFormat is "json".
	Data json.RawMessage `json:"data,omitempty"`

	// Error contains error information if the request failed.
	Error string `json:"error,omitempty"`

	// Metadata contains additional response metadata.
	Metadata map[string]interface{} `json:"metadata,omitempty"`

	// Timestamp when the response was received.
	Timestamp time.Time `json:"timestamp"`
}

// StreamingResponse represents a streaming response from an ACP agent.
type StreamingResponse struct {
	// Type indicates the type of streaming data ("start", "text", "json", "error", "done").
	Type string `json:"type"`

	// Content contains the streaming content.
	Content string `json:"content,omitempty"`

	// Data contains structured data for "json" type responses.
	Data json.RawMessage `json:"data,omitempty"`

	// Error contains error information for "error" type responses.
	Error string `json:"error,omitempty"`

	// Timestamp when the streaming data was received.
	Timestamp time.Time `json:"timestamp"`
}

// ConnectionConfig represents ACP connection configuration.
type ConnectionConfig struct {
	// BinaryPath is the path to the agy executable. Defaults to "agy" when empty.
	BinaryPath string `json:"binary_path,omitempty"`

	// Agent is the optional agent name passed via --agent when non-empty.
	Agent string `json:"agent,omitempty"`

	// Cwd is the working directory for the ACP session (must be an absolute path).
	Cwd string `json:"cwd,omitempty"`

	// Env holds extra KEY=VALUE environment variables merged with kaironbin.Environ().
	Env []string `json:"env,omitempty"`

	// PathAuthorizer guards fs/read_text_file and fs/write_text_file.
	// When nil, file system capabilities stay disabled and file calls fail closed.
	PathAuthorizer PathAuthorizer `json:"-"`

	// PermissionHandler routes agent permission prompts to the caller (for example,
	// the daemon or CEO UI). When nil, RequestPermission denies by default.
	PermissionHandler PermissionHandler `json:"-"`

	// MaxRetries is the maximum number of retry attempts.
	MaxRetries int `json:"max_retries,omitempty"`

	// RetryDelay is the delay between retry attempts.
	RetryDelay time.Duration `json:"retry_delay,omitempty"`

	// ConnectionTimeout is the timeout for establishing connections.
	ConnectionTimeout time.Duration `json:"connection_timeout,omitempty"`

	// RequestTimeout is the default timeout for requests.
	RequestTimeout time.Duration `json:"request_timeout,omitempty"`
}

// Client defines the interface for ACP client operations.
type Client interface {
	// Connect establishes a connection to the ACP server.
	Connect(ctx context.Context) error

	// Disconnect closes the connection to the ACP server.
	Disconnect() error

	// IsConnected returns true if connected to the ACP server.
	IsConnected() bool

	// SendMessage sends a message to an agent and returns the response.
	SendMessage(ctx context.Context, req *MessageRequest) (*MessageResponse, error)

	// StreamMessage sends a message to an agent and returns a streaming response.
	StreamMessage(ctx context.Context, req *MessageRequest) (<-chan *StreamingResponse, error)

	// Close closes the client and cleans up resources.
	Close() error
}

// StreamReader wraps an io.Reader to provide streaming response parsing.
type StreamReader interface {
	io.Reader

	// ReadResponse reads the next streaming response.
	ReadResponse() (*StreamingResponse, error)

	// IsDone returns true if the stream is complete.
	IsDone() bool
}

// AuthProvider defines the interface for ACP authentication.
type AuthProvider interface {
	// GetCredentials returns the authentication credentials.
	GetCredentials(ctx context.Context) (map[string]string, error)

	// RefreshCredentials refreshes the authentication credentials.
	RefreshCredentials(ctx context.Context) error
}

// DefaultConnectionConfig returns default connection configuration for `agy acp`.
func DefaultConnectionConfig() *ConnectionConfig {
	cwd, err := os.Getwd()
	if err != nil {
		// Use absolute fallback when Getwd fails (e.g., dir deleted, permission issues)
		cwd = os.TempDir()
	}

	// Ensure absolute path unconditionally
	if !filepath.IsAbs(cwd) {
		absCwd, err := filepath.Abs(cwd)
		if err != nil {
			// Final fallback to temp dir if Abs fails
			cwd = os.TempDir()
		} else {
			cwd = absCwd
		}
	}

	return &ConnectionConfig{
		BinaryPath:        DefaultBinaryPath,
		Agent:             "",
		Cwd:               cwd,
		MaxRetries:        3,
		RetryDelay:        1 * time.Second,
		ConnectionTimeout: 30 * time.Second,
		RequestTimeout:    60 * time.Second,
	}
}

// ValidateConnectionConfig validates a ConnectionConfig.
func ValidateConnectionConfig(config *ConnectionConfig) error {
	if config == nil {
		return ErrInvalidConfig
	}

	if config.BinaryPath != "" && strings.TrimSpace(config.BinaryPath) == "" {
		return fmt.Errorf("%w: binary path cannot be whitespace-only", ErrInvalidBinary)
	}

	if isKiroCLIBinary(config.BinaryPath) {
		return fmt.Errorf("%w: kiro-cli is not supported; use agy", ErrInvalidBinary)
	}

	if config.Agent != "" && strings.TrimSpace(config.Agent) == "" {
		return fmt.Errorf("%w: agent name cannot be whitespace-only", ErrInvalidConfig)
	}

	for _, kv := range config.Env {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			return fmt.Errorf("%w: invalid env entry %q (want KEY=VALUE)", ErrInvalidConfig, kv)
		}
	}

	if config.Cwd == "" {
		return errors.New("working directory (cwd) is required")
	}

	if !filepath.IsAbs(config.Cwd) {
		return errors.New("working directory (cwd) must be an absolute path")
	}

	if config.ConnectionTimeout <= 0 || config.RequestTimeout <= 0 {
		return errors.New("timeouts must be positive")
	}

	return nil
}

// isKiroCLIBinary reports whether binary points to kiro-cli (with or without
// directory prefixes or a Windows .exe suffix).
func isKiroCLIBinary(binary string) bool {
	trimmed := strings.TrimSpace(binary)
	if trimmed == "" {
		return false
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	base := normalized
	if idx := strings.LastIndex(normalized, "/"); idx >= 0 {
		base = normalized[idx+1:]
	}
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	return base == "kiro-cli"
}

// ValidateMessageRequest validates a MessageRequest.
func ValidateMessageRequest(req *MessageRequest) error {
	if req == nil {
		return ErrInvalidRequest
	}

	if req.Message == "" {
		return ErrMissingMessage
	}

	if req.ResponseFormat != "" && req.ResponseFormat != "json" && req.ResponseFormat != "text" {
		return ErrInvalidResponseFormat
	}

	return nil
}
